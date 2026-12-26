package tunnel

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemotePathMapperCrossOS(t *testing.T) {
	// 1. Windows full device (virtual drive root)
	winRoots := FileRootsResponse{
		OS:      "windows",
		PathSep: `\`,
		HomeDir: `C:\Users\alice`,
		Roots: []FileRoot{
			{Name: "桌面", Path: `C:\Users\alice\Desktop`, Kind: "shortcut"},
			{Name: "本地磁盘 (C:)", Path: `C:\`, Kind: "drive", TotalBytes: 500 << 30, FreeBytes: 120 << 30},
			{Name: "数据盘 (D:)", Path: `D:\`, Kind: "drive", TotalBytes: 1000 << 30, FreeBytes: 400 << 30},
		},
	}
	wm := newRemotePathMapper(winRoots, "")
	if !wm.isVirtualDriveRoot {
		t.Fatalf("expected virtual drive root for windows full-device mount")
	}
	if p, vroot, ok := wm.MountRelToRemote(""); !ok || !vroot || p != "" {
		t.Fatalf("win root mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
	if p, vroot, ok := wm.MountRelToRemote("c"); !ok || vroot || p != `C:\` {
		t.Fatalf("win drive mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
	if p, vroot, ok := wm.MountRelToRemote("D/00.Dev/my_project/readme.md"); !ok || vroot || p != `D:\00.Dev\my_project\readme.md` {
		t.Fatalf("win subpath mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
	if _, _, ok := wm.MountRelToRemote("notadrive"); ok {
		t.Fatalf("expected invalid windows top-level entry rejected")
	}
	if _, _, ok := wm.MountRelToRemote("C/../D"); ok {
		t.Fatalf("expected path traversal rejected")
	}
	drives := wm.DriveEntriesFromRoots(winRoots)
	if len(drives) != 2 || drives[0].Name != "C" || drives[1].Name != "D" || drives[1].Path != `D:\` {
		t.Fatalf("unexpected drive entries: %+v", drives)
	}
	if parent, name, ok := wm.RemoteParentAndName(`C:\hello.txt`); !ok || parent != `C:\` || name != "hello.txt" {
		t.Fatalf("win drive root parent split failed: parent=%q name=%q ok=%v", parent, name, ok)
	}
	if parent, name, ok := wm.RemoteParentAndName(`D:\dir\sub\file.bin`); !ok || parent != `D:\dir\sub` || name != "file.bin" {
		t.Fatalf("win nested parent split failed: parent=%q name=%q ok=%v", parent, name, ok)
	}

	// 2. Windows explicit remote subdirectory
	wsub := newRemotePathMapper(winRoots, `D:/00.Dev/work`)
	if wsub.isVirtualDriveRoot {
		t.Fatalf("explicit windows path should not use virtual drive root")
	}
	if p, vroot, ok := wsub.MountRelToRemote(""); !ok || vroot || p != `D:\00.Dev\work` {
		t.Fatalf("win sub root mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
	if p, vroot, ok := wsub.MountRelToRemote("a/b.txt"); !ok || vroot || p != `D:\00.Dev\work\a\b.txt` {
		t.Fatalf("win sub child mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}

	// 3. Linux / macOS root
	linRoots := FileRootsResponse{OS: "linux", PathSep: "/", HomeDir: "/home/bob"}
	lm := newRemotePathMapper(linRoots, "")
	if p, vroot, ok := lm.MountRelToRemote(""); !ok || vroot || p != "/" {
		t.Fatalf("linux root mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
	if p, vroot, ok := lm.MountRelToRemote("var/log/syslog"); !ok || vroot || p != "/var/log/syslog" {
		t.Fatalf("linux child mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
	if parent, name, ok := lm.RemoteParentAndName("/a.txt"); !ok || parent != "/" || name != "a.txt" {
		t.Fatalf("unix root parent split failed: parent=%q name=%q ok=%v", parent, name, ok)
	}

	// 4. Android default mounts internal storage
	andRoots := FileRootsResponse{OS: "android", PathSep: "/", HomeDir: "/storage/emulated/0"}
	am := newRemotePathMapper(andRoots, "")
	if p, vroot, ok := am.MountRelToRemote("DCIM/photo.jpg"); !ok || vroot || p != "/storage/emulated/0/DCIM/photo.jpg" {
		t.Fatalf("android path mismatch: p=%q vroot=%v ok=%v", p, vroot, ok)
	}
}

func TestMountDiskCacheSingleflightAndLRUEviction(t *testing.T) {
	cache, err := newMountDiskCache(1) // 1 MiB budget
	if err != nil {
		t.Fatal(err)
	}
	cacheDir := cache.TempDir()
	defer cache.Close()

	// Concurrent Acquire on the same key must deduplicate into a single fetchFn call.
	var fetchCalls atomic.Int32
	payloadA := bytes.Repeat([]byte("A"), 600*1024)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, rel, aErr := cache.Acquire("/a.bin", int64(len(payloadA)), 1000, func(dst *os.File) (int64, int64, error) {
				fetchCalls.Add(1)
				time.Sleep(30 * time.Millisecond)
				n, wErr := dst.Write(payloadA)
				return int64(n), 1000, wErr
			})
			if aErr != nil {
				t.Errorf("Acquire failed: %v", aErr)
				return
			}
			raw, rErr := os.ReadFile(p)
			rel()
			if rErr != nil || !bytes.Equal(raw, payloadA) {
				t.Errorf("cached content mismatch: err=%v len=%d", rErr, len(raw))
			}
		}()
	}
	wg.Wait()
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("expected 1 singleflight fetch, got %d", got)
	}

	// Adding a second 600 KiB entry exceeds 1 MiB budget -> unpinned /a.bin must be evicted.
	payloadB := bytes.Repeat([]byte("B"), 600*1024)
	pB, relB, err := cache.Acquire("/b.bin", int64(len(payloadB)), 2000, func(dst *os.File) (int64, int64, error) {
		n, wErr := dst.Write(payloadB)
		return int64(n), 2000, wErr
	})
	if err != nil {
		t.Fatalf("Acquire /b.bin failed: %v", err)
	}
	relB()
	if _, err := os.Stat(pB); err != nil {
		t.Fatalf("expected /b.bin kept in cache: %v", err)
	}
	cache.mu.Lock()
	_, hasA := cache.entries[cache.cacheKey("/a.bin", int64(len(payloadA)), 1000)]
	cache.mu.Unlock()
	if hasA {
		t.Fatalf("expected /a.bin evicted under LRU 1 MiB limit")
	}

	cache.InvalidatePath("/b.bin")
	if _, err := os.Stat(pB); !os.IsNotExist(err) {
		t.Fatalf("expected invalidated blob removed from disk")
	}

	cache.Close()
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("expected cache temp dir cleaned up on Close()")
	}
}

func TestRemoteFileRangeReadMoveTruncateAndPushOverQUIC(t *testing.T) {
	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()

	room := "mnt-rpc-test"
	token := "mnt-secret-token"
	srv, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: token})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Run(srvCtx) }()
	relayAddr := srv.Addr().String()

	hostStateDir := filepath.Join(t.TempDir(), "host")
	clientStateDir := filepath.Join(t.TempDir(), "client")

	hostSvc, err := StartHost(HostConfig{
		ServerAddr:          relayAddr,
		Room:                room,
		Token:               token,
		TargetAddr:          "127.0.0.1:9",
		StreamTargetAddr:    "off",
		DisableAutoStreamer: true,
		Headless:            true,
		BindIP:              "127.0.0.1",
		StateDir:            hostStateDir,
		AutoPinClients:      true,
		LanPairPort:         -1,
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(srvCtx) }()
	time.Sleep(150 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:     relayAddr,
		Room:           room,
		Token:          token,
		Mode:           ModeRelay,
		BindIP:         "127.0.0.1",
		IdentityDir:    clientStateDir,
		STUNProbeAddrs: []string{},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()
	conn := sess.QUICConn()

	workDir := t.TempDir()
	// 1. Push a file from io.Reader via RemotePushFileFromReaderOnConn
	content := []byte("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	pushedPath, err := RemotePushFileFromReaderOnConn(ctx, conn, workDir, "sample.txt", int64(len(content)), 1700000000000, bytes.NewReader(content), FileConflictOverwrite)
	if err != nil || filepath.Base(pushedPath) != "sample.txt" {
		t.Fatalf("RemotePushFileFromReaderOnConn failed: path=%q err=%v", pushedPath, err)
	}

	// 2. Stat via RemoteStatPathOnConn
	stEnt, err := RemoteStatPathOnConn(ctx, conn, pushedPath)
	if err != nil || stEnt.Size != int64(len(content)) || stEnt.IsDir {
		t.Fatalf("RemoteStatPathOnConn mismatch: %+v err=%v", stEnt, err)
	}

	// 3. Partial range read via RemotePullFileRangeOnConn
	slice, totalSz, _, applied, err := RemotePullFileRangeOnConn(ctx, conn, pushedPath, 10, 16)
	if err != nil || !applied || totalSz != int64(len(content)) || string(slice) != "abcdefghijklmnop" {
		t.Fatalf("RemotePullFileRangeOnConn mismatch: slice=%q total=%d applied=%v err=%v", string(slice), totalSz, applied, err)
	}
	// Range read past EOF returns empty slice without error
	eofSlice, _, _, appliedEOF, err := RemotePullFileRangeOnConn(ctx, conn, pushedPath, 999, 16)
	if err != nil || !appliedEOF || len(eofSlice) != 0 {
		t.Fatalf("EOF range read mismatch: len=%d applied=%v err=%v", len(eofSlice), appliedEOF, err)
	}

	// 4. Truncate via RemoteTruncatePathOnConn
	truncEnt, err := RemoteTruncatePathOnConn(ctx, conn, pushedPath, 10)
	if err != nil || truncEnt.Size != 10 {
		t.Fatalf("RemoteTruncatePathOnConn failed: %+v err=%v", truncEnt, err)
	}
	var pulled bytes.Buffer
	if sz, _, err := RemotePullFileToWriterOnConn(ctx, conn, pushedPath, &pulled); err != nil || sz != 10 || pulled.String() != "0123456789" {
		t.Fatalf("RemotePullFileToWriterOnConn after truncate mismatch: sz=%d body=%q err=%v", sz, pulled.String(), err)
	}

	// 5. Cross-directory move + atomic overwrite via RemoteMovePathOnConn
	subDir := filepath.Join(workDir, "dest-sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dstPath := filepath.Join(subDir, "moved.txt")
	if err := os.WriteFile(dstPath, []byte("old-target"), 0o644); err != nil {
		t.Fatal(err)
	}
	movedEnt, err := RemoteMovePathOnConn(ctx, conn, pushedPath, dstPath, true)
	if err != nil || !strings.EqualFold(movedEnt.Path, dstPath) {
		t.Fatalf("RemoteMovePathOnConn failed: %+v err=%v", movedEnt, err)
	}
	if _, err := os.Stat(pushedPath); !os.IsNotExist(err) {
		t.Fatalf("expected source path removed after move")
	}
	gotMoved, err := os.ReadFile(dstPath)
	if err != nil || string(gotMoved) != "0123456789" {
		t.Fatalf("moved file content mismatch: %q err=%v", string(gotMoved), err)
	}
}

func TestResolveSavedMountRulePriorityAndPrefixes(t *testing.T) {
	peers := []HeadlessPeerProfile{
		{
			ID:                  "peer-1",
			Name:                "HUAWEI",
			PeerCertFingerprint: "464EED111111111111111111111111111111111111111111111111111146CFCB",
			Mounts: []MountRule{
				{ID: "mnt-aaa111", MountPoint: "/mnt/ldq/HUAWEI", Enabled: true},
			},
		},
		{
			ID:                  "peer-2",
			Name:                "HUAWEI Tab S9 Plus",
			PeerCertFingerprint: "ABCDEF2222222222222222222222222222222222222222222222222222999999",
			Mounts: []MountRule{
				{ID: "mnt-bbb222", MountPoint: "/mnt/ldq/HUAWEI-Tab-S9-Plus", Enabled: true},
			},
		},
		{
			ID:                  "peer-3",
			Name:                "MacBook Pro",
			PeerCertFingerprint: "1122334455667788990011223344556677889900112233445566778899001122",
			Mounts: []MountRule{
				{ID: "mnt-ccc333", MountPoint: "/mnt/ldq/MacBook-Pro", Enabled: true},
			},
		},
	}

	// Exact peer name "HUAWEI" wins cleanly over prefix collision with "HUAWEI Tab S9 Plus".
	if pi, ri, err := resolveSavedMountRule(peers, "", "HUAWEI"); err != nil || pi != 0 || ri != 0 {
		t.Fatalf("exact peer match failed: pi=%d ri=%d err=%v", pi, ri, err)
	}
	// Space-containing full peer name works directly.
	if pi, ri, err := resolveSavedMountRule(peers, "", "HUAWEI Tab S9 Plus"); err != nil || pi != 1 || ri != 0 {
		t.Fatalf("spaced peer name match failed: pi=%d ri=%d err=%v", pi, ri, err)
	}
	// Unique prefix matches "MacBook Pro".
	if pi, ri, err := resolveSavedMountRule(peers, "", "MacBook"); err != nil || pi != 2 || ri != 0 {
		t.Fatalf("peer name prefix match failed: pi=%d ri=%d err=%v", pi, ri, err)
	}
	// Mountpoint sanitized basename matches cleanly without spaces.
	if pi, ri, err := resolveSavedMountRule(peers, "", "HUAWEI-Tab-S9-Plus"); err != nil || pi != 1 || ri != 0 {
		t.Fatalf("mountpoint basename match failed: pi=%d ri=%d err=%v", pi, ri, err)
	}
	// 6+ hex fingerprint prefix matches cleanly.
	if pi, ri, err := resolveSavedMountRule(peers, "", "abcdef22"); err != nil || pi != 1 || ri != 0 {
		t.Fatalf("fingerprint prefix match failed: pi=%d ri=%d err=%v", pi, ri, err)
	}
	// Ambiguous prefix returns error instead of guessing.
	if _, _, err := resolveSavedMountRule(peers, "", "HUA"); err == nil {
		t.Fatalf("expected ambiguous prefix error for HUA")
	}

	// Verify 1-based numeric index aligns with HeadlessMountManager.Statuses() sorted order
	// even when JSON peer order is unsorted ("HUAWEI" before "104deMac-mini.local").
	unsorted := []HeadlessPeerProfile{
		{
			ID:     "peer-win",
			Name:   "HUAWEI",
			Mounts: []MountRule{{ID: "mnt-win", MountPoint: "/mnt/ldq/HUAWEI", Enabled: true}},
		},
		{
			ID:     "peer-mac",
			Name:   "104deMac-mini.local",
			Mounts: []MountRule{{ID: "mnt-mac", MountPoint: "/mnt/ldq/104deMac-mini.local", Enabled: true}},
		},
	}
	if pi, ri, err := resolveSavedMountRule(unsorted, "", "1"); err != nil || unsorted[pi].Mounts[ri].ID != "mnt-mac" {
		t.Fatalf("index 1 should resolve to sorted first mount (104deMac-mini.local), got pi=%d ri=%d err=%v", pi, ri, err)
	}
	if pi, ri, err := resolveSavedMountRule(unsorted, "", "2"); err != nil || unsorted[pi].Mounts[ri].ID != "mnt-win" {
		t.Fatalf("index 2 should resolve to sorted second mount (HUAWEI), got pi=%d ri=%d err=%v", pi, ri, err)
	}
}
