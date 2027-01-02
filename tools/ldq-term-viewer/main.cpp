#include "mini_json.hpp"
#include "pipe_client.hpp"
#include "term_renderer.hpp"
#include "terminal_buffer.hpp"
#include "themes.hpp"

#include <windows.h>
#include <windowsx.h>
#include <dwmapi.h>
#include <imm.h>
#include <shellapi.h>
#include <wincodec.h>
#pragma comment(lib, "windowscodecs.lib")

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <memory>
#include <set>
#include <string>
#include <vector>

namespace ldq::termui {

static constexpr UINT_PTR kTimerBlink     = 1;
static constexpr UINT_PTR kTimerAnim      = 2;
static constexpr UINT_PTR kTimerBgSync    = 3;
static constexpr UINT_PTR kTimerReconnect = 4;
static constexpr UINT_PTR kTimerToast      = 5;
static constexpr UINT_PTR kTimerTermTileHold = 6;
static constexpr UINT_PTR kTimerTrayCleanup = 7;

static constexpr UINT WM_TERM_TRAY_NOTIFY = WM_APP + 42;
static constexpr UINT kTrayNotifyIconId = 1;

static constexpr DWORD kAttachBackoffMs[] = {500, 1000, 2000, 4000, 5000};

static constexpr int kIdCredUser     = 201;
static constexpr int kIdCredPass     = 202;
static constexpr int kIdCredDomain   = 203;
static constexpr int kIdCredElevated = 204;
static constexpr int kIdCredSave     = 205;
static constexpr int kIdCredOk       = 206;
static constexpr int kIdCredCancel   = 207;
static constexpr int kIdCredClear    = 208;
static constexpr int kIdRenameEdit   = 209;
static constexpr int kIdFontSearchEdit = 210;

static COLORREF rgbToColorRef(uint32_t c) {
  return RGB((c >> 16) & 0xFF, (c >> 8) & 0xFF, c & 0xFF);
}

static constexpr UINT kMenuShellAdminBase  = 1000;
static constexpr UINT kMenuShellNormalBase = 1100;
static constexpr UINT kMenuForceLogon      = 1200;
static constexpr ULONG_PTR kLocalFocusCopyDataTag = 0x4C445146u; // 'LDQF'
static constexpr wchar_t kLocalInstanceMutexName[] = L"Local\\LdqTermViewerLocalSingle";
static constexpr wchar_t kLocalWindowPropName[] = L"LdqLocalTermViewer";

static bool isCurrentProcessElevated() {
  HANDLE tok = nullptr;
  if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &tok)) return false;
  TOKEN_ELEVATION elev{};
  DWORD sz = 0;
  bool ok = GetTokenInformation(tok, TokenElevation, &elev, sizeof(elev), &sz) != FALSE;
  CloseHandle(tok);
  return ok && elev.TokenIsElevated != 0;
}

static std::wstring quoteWinArg(const std::wstring& s) {
  if (s.empty()) return L"\"\"";
  if (s.find_first_of(L" \t\"") == std::wstring::npos) return s;
  std::wstring out = L"\"";
  size_t bs = 0;
  for (wchar_t ch : s) {
    if (ch == L'\\') {
      bs++;
    } else if (ch == L'"') {
      out.append(bs * 2 + 1, L'\\');
      out.push_back(L'"');
      bs = 0;
    } else {
      out.append(bs, L'\\');
      bs = 0;
      out.push_back(ch);
    }
  }
  out.append(bs * 2, L'\\');
  out.push_back(L'"');
  return out;
}

static std::wstring findLocalTermHostExe() {
  wchar_t selfBuf[MAX_PATH] = {};
  DWORD len = GetModuleFileNameW(nullptr, selfBuf, MAX_PATH);
  if (len > 0 && len < MAX_PATH) {
    std::wstring selfPath(selfBuf, len);
    size_t sep = selfPath.find_last_of(L"\\/");
    if (sep != std::wstring::npos) {
      std::wstring dir = selfPath.substr(0, sep);
      std::wstring cand = dir + L"\\ldq-term-host.exe";
      DWORD attr = GetFileAttributesW(cand.c_str());
      if (attr != INVALID_FILE_ATTRIBUTES && !(attr & FILE_ATTRIBUTE_DIRECTORY)) return cand;
    }
  }
  wchar_t appData[MAX_PATH] = {};
  if (GetEnvironmentVariableW(L"LOCALAPPDATA", appData, MAX_PATH) > 0) {
    std::wstring cand = std::wstring(appData) + L"\\ldq-remote\\bin\\ldq-term-host.exe";
    DWORD attr = GetFileAttributesW(cand.c_str());
    if (attr != INVALID_FILE_ATTRIBUTES && !(attr & FILE_ATTRIBUTE_DIRECTORY)) return cand;
  }
  return {};
}

static HWND findExistingLocalTermWindow() {
  HWND found = nullptr;
  EnumWindows([](HWND hw, LPARAM lp) -> BOOL {
    if (!IsWindow(hw)) return TRUE;
    wchar_t cls[64] = {};
    if (GetClassNameW(hw, cls, 64) == 0) return TRUE;
    if (std::wcscmp(cls, L"LdqNativeTermWindow") != 0) return TRUE;
    if (GetPropW(hw, kLocalWindowPropName) != nullptr) {
      *reinterpret_cast<HWND*>(lp) = hw;
      return FALSE;
    }
    return TRUE;
  }, reinterpret_cast<LPARAM>(&found));
  return found;
}

static bool forwardFocusToExistingLocal(const std::string& focusSessionId) {
  HANDLE mutex = CreateMutexW(nullptr, FALSE, kLocalInstanceMutexName);
  bool exists = (mutex != nullptr && GetLastError() == ERROR_ALREADY_EXISTS);
  HWND existing = findExistingLocalTermWindow();
  if (!existing && exists) {
    for (int i = 0; i < 20 && !existing; ++i) {
      Sleep(50);
      existing = findExistingLocalTermWindow();
    }
  }
  if (mutex) CloseHandle(mutex);
  if (!existing) return false;
  COPYDATASTRUCT cds{};
  cds.dwData = kLocalFocusCopyDataTag;
  cds.cbData = static_cast<DWORD>(focusSessionId.size());
  cds.lpData = focusSessionId.empty() ? nullptr : const_cast<char*>(focusSessionId.data());
  DWORD targetPid = 0;
  GetWindowThreadProcessId(existing, &targetPid);
  if (targetPid != 0) {
    AllowSetForegroundWindow(targetPid);
  }
  DWORD_PTR res = 0;
  SendMessageTimeoutW(existing, WM_COPYDATA, 0, reinterpret_cast<LPARAM>(&cds),
                      SMTO_ABORTIFHUNG | SMTO_NORMAL, 1500, &res);
  SetForegroundWindow(existing);
  return true;
}

static std::wstring makeLocalPipeName() {
  LARGE_INTEGER qpc{};
  QueryPerformanceCounter(&qpc);
  wchar_t buf[128] = {};
  std::swprintf(buf, 128, L"\\\\.\\pipe\\ldq-term-local-ui-%lu-%llu-%llx",
                static_cast<unsigned long>(GetCurrentProcessId()),
                static_cast<unsigned long long>(GetTickCount64()),
                static_cast<unsigned long long>(qpc.QuadPart));
  return buf;
}

static std::string wideToUtf8(const std::wstring& w) {
  if (w.empty()) return {};
  int need = WideCharToMultiByte(CP_UTF8, 0, w.data(), static_cast<int>(w.size()), nullptr, 0, nullptr, nullptr);
  if (need <= 0) return {};
  std::string out(static_cast<size_t>(need), '\0');
  WideCharToMultiByte(CP_UTF8, 0, w.data(), static_cast<int>(w.size()), out.data(), need, nullptr, nullptr);
  return out;
}

static std::wstring utf8ToWideStr(const std::string& s) {
  if (s.empty()) return {};
  int need = MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (need <= 0) return {};
  std::wstring out(static_cast<size_t>(need), L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), out.data(), need);
  return out;
}

static bool spawnLocalTermHostBridge(const std::wstring& hostExe,
                                     const std::wstring& pipeName,
                                     const std::string& theme,
                                     const std::string& focusSessionId) {
  std::wstring cmd = quoteWinArg(hostExe) + L" serve-ui --pipe " + quoteWinArg(pipeName)
                     + L" --theme " + (theme == "light" ? L"light" : L"dark");
  if (!focusSessionId.empty()) {
    cmd += L" --focus-session " + quoteWinArg(utf8ToWideStr(focusSessionId));
  }
  std::vector<wchar_t> cmdBuf(cmd.begin(), cmd.end());
  cmdBuf.push_back(L'\0');

  STARTUPINFOW si{};
  si.cb = sizeof(si);
  si.dwFlags = STARTF_USESHOWWINDOW;
  si.wShowWindow = SW_HIDE;
  PROCESS_INFORMATION pi{};
  BOOL ok = CreateProcessW(hostExe.c_str(), cmdBuf.data(), nullptr, nullptr, FALSE,
                           CREATE_NO_WINDOW, nullptr, nullptr, &si, &pi);
  if (!ok) return false;
  CloseHandle(pi.hThread);
  CloseHandle(pi.hProcess);
  return true;
}

static std::string getClipboardUtf8(HWND hwnd) {
  if (!OpenClipboard(hwnd)) return {};
  std::string out;
  HANDLE h = GetClipboardData(CF_UNICODETEXT);
  if (h) {
    const auto* ws = static_cast<const wchar_t*>(GlobalLock(h));
    if (ws) {
      out = wideToUtf8(ws);
      GlobalUnlock(h);
    }
  }
  CloseClipboard();
  return out;
}

static bool setClipboardUtf8(HWND hwnd, const std::string& utf8) {
  if (utf8.empty()) return false;
  std::wstring w = utf8ToWideStr(utf8);
  if (w.empty()) return false;
  if (!OpenClipboard(hwnd)) return false;
  EmptyClipboard();
  size_t bytes = (w.size() + 1) * sizeof(wchar_t);
  HGLOBAL h = GlobalAlloc(GMEM_MOVEABLE, bytes);
  if (h) {
    void* dst = GlobalLock(h);
    if (dst) {
      std::memcpy(dst, w.c_str(), bytes);
      GlobalUnlock(h);
      SetClipboardData(CF_UNICODETEXT, h);
    } else {
      GlobalFree(h);
    }
  }
  CloseClipboard();
  return true;
}

static bool isImageExtUtf8(const std::string& path) {
  size_t dot = path.find_last_of('.');
  if (dot == std::string::npos || dot + 1 >= path.size()) return false;
  std::string ext = path.substr(dot);
  for (char& ch : ext) {
    if (ch >= 'A' && ch <= 'Z') ch = static_cast<char>(ch - 'A' + 'a');
  }
  return ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" ||
         ext == ".gif" || ext == ".bmp" || ext == ".svg" || ext == ".avif" ||
         ext == ".heic" || ext == ".tif" || ext == ".tiff" || ext == ".ico";
}

static bool areAllImagePaths(const std::vector<std::string>& paths) {
  if (paths.empty()) return false;
  for (const auto& p : paths) {
    if (!isImageExtUtf8(p)) return false;
  }
  return true;
}

static std::vector<std::string> collectDropFiles(HDROP hDrop, bool allowDirs) {
  std::vector<std::string> out;
  if (!hDrop) return out;
  UINT count = DragQueryFileW(hDrop, 0xFFFFFFFFu, nullptr, 0);
  if (count > 16) count = 16;
  for (UINT i = 0; i < count; ++i) {
    UINT len = DragQueryFileW(hDrop, i, nullptr, 0);
    if (len == 0 || len > 32767) continue;
    std::wstring buf(len + 1, L'\0');
    if (DragQueryFileW(hDrop, i, buf.data(), len + 1) == 0) continue;
    buf.resize(len);
    DWORD attrs = GetFileAttributesW(buf.c_str());
    if (attrs == INVALID_FILE_ATTRIBUTES) continue;
    if (!allowDirs && (attrs & FILE_ATTRIBUTE_DIRECTORY) != 0) continue;
    std::string u8 = wideToUtf8(buf);
    if (!u8.empty()) out.push_back(std::move(u8));
  }
  return out;
}

static std::vector<std::string> getClipboardDroppedFiles(HWND hwnd, bool allowDirs) {
  std::vector<std::string> out;
  if (!IsClipboardFormatAvailable(CF_HDROP)) return out;
  if (!OpenClipboard(hwnd)) return out;
  HANDLE h = GetClipboardData(CF_HDROP);
  if (h) {
    out = collectDropFiles(static_cast<HDROP>(h), allowDirs);
  }
  CloseClipboard();
  return out;
}

static bool saveHBitmapToPngWic(HBITMAP hbmp, const std::wstring& outPath) {
  if (!hbmp || outPath.empty()) return false;
  IWICImagingFactory* factory = nullptr;
  HRESULT hr = CoCreateInstance(CLSID_WICImagingFactory, nullptr, CLSCTX_INPROC_SERVER,
                                IID_PPV_ARGS(&factory));
  if (FAILED(hr) || !factory) return false;

  IWICBitmap* wicBmp = nullptr;
  IWICStream* stream = nullptr;
  IWICBitmapEncoder* encoder = nullptr;
  IWICBitmapFrameEncode* frame = nullptr;
  bool ok = false;

  // Clipboard CF_BITMAP screenshots typically carry 0 in the alpha channel; ignore alpha so
  // encoded PNG stays opaque.
  hr = factory->CreateBitmapFromHBITMAP(hbmp, nullptr, WICBitmapIgnoreAlpha, &wicBmp);
  if (SUCCEEDED(hr) && wicBmp) {
    hr = factory->CreateStream(&stream);
  }
  if (SUCCEEDED(hr) && stream) {
    hr = stream->InitializeFromFilename(outPath.c_str(), GENERIC_WRITE);
  }
  if (SUCCEEDED(hr)) {
    hr = factory->CreateEncoder(GUID_ContainerFormatPng, nullptr, &encoder);
  }
  if (SUCCEEDED(hr) && encoder) {
    hr = encoder->Initialize(stream, WICBitmapEncoderNoCache);
  }
  if (SUCCEEDED(hr)) {
    hr = encoder->CreateNewFrame(&frame, nullptr);
  }
  if (SUCCEEDED(hr) && frame) {
    hr = frame->Initialize(nullptr);
  }
  if (SUCCEEDED(hr)) {
    UINT w = 0, h = 0;
    wicBmp->GetSize(&w, &h);
    if (w > 0 && h > 0) {
      frame->SetSize(w, h);
      WICPixelFormatGUID fmt = GUID_WICPixelFormat32bppBGRA;
      frame->SetPixelFormat(&fmt);
      hr = frame->WriteSource(wicBmp, nullptr);
      if (SUCCEEDED(hr)) hr = frame->Commit();
      if (SUCCEEDED(hr)) hr = encoder->Commit();
      ok = SUCCEEDED(hr);
    }
  }
  if (frame) frame->Release();
  if (encoder) encoder->Release();
  if (stream) stream->Release();
  if (wicBmp) wicBmp->Release();
  factory->Release();
  if (!ok) DeleteFileW(outPath.c_str());
  return ok;
}

static bool extractClipboardImageToTempPng(HWND hwnd, std::string& outUtf8Path, uint64_t& outBytes) {
  outUtf8Path.clear();
  outBytes = 0;
  static const UINT cfPng = RegisterClipboardFormatW(L"PNG");
  bool hasPng = (cfPng != 0 && IsClipboardFormatAvailable(cfPng));
  bool hasBmp = (IsClipboardFormatAvailable(CF_BITMAP) || IsClipboardFormatAvailable(CF_DIB) ||
                 IsClipboardFormatAvailable(CF_DIBV5));
  if (!hasPng && !hasBmp) return false;

  wchar_t tmpDir[MAX_PATH]{};
  DWORD dLen = GetTempPathW(MAX_PATH, tmpDir);
  if (dLen == 0 || dLen >= MAX_PATH) return false;
  static uint32_t sClipSeq = 0;
  std::wstring tmpPath = std::wstring(tmpDir) + L"ldq-term-clip-" +
                         std::to_wstring(GetCurrentProcessId()) + L"-" +
                         std::to_wstring(++sClipSeq) + L".png";

  if (!OpenClipboard(hwnd)) return false;
  bool ok = false;
  if (hasPng) {
    HANDLE h = GetClipboardData(cfPng);
    if (h) {
      SIZE_T sz = GlobalSize(h);
      const void* ptr = GlobalLock(h);
      if (ptr && sz >= 8 && sz <= 20u * 1024u * 1024u) {
        const auto* b = static_cast<const uint8_t*>(ptr);
        if (b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G') {
          HANDLE hf = CreateFileW(tmpPath.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_ALWAYS,
                                  FILE_ATTRIBUTE_TEMPORARY, nullptr);
          if (hf != INVALID_HANDLE_VALUE) {
            DWORD written = 0;
            if (WriteFile(hf, ptr, static_cast<DWORD>(sz), &written, nullptr) && written == sz) {
              ok = true;
              outBytes = static_cast<uint64_t>(sz);
            }
            CloseHandle(hf);
          }
        }
      }
      if (ptr) GlobalUnlock(h);
    }
  }
  if (!ok && hasBmp) {
    HBITMAP hbmp = static_cast<HBITMAP>(GetClipboardData(CF_BITMAP));
    if (hbmp && saveHBitmapToPngWic(hbmp, tmpPath)) {
      WIN32_FILE_ATTRIBUTE_DATA fad{};
      if (GetFileAttributesExW(tmpPath.c_str(), GetFileExInfoStandard, &fad)) {
        outBytes = (static_cast<uint64_t>(fad.nFileSizeHigh) << 32) | fad.nFileSizeLow;
        ok = outBytes > 0;
      }
    }
  }
  CloseClipboard();
  if (!ok) {
    DeleteFileW(tmpPath.c_str());
    return false;
  }
  outUtf8Path = wideToUtf8(tmpPath);
  return !outUtf8Path.empty();
}

static std::wstring formatByteSizeW(uint64_t bytes) {
  wchar_t buf[64]{};
  if (bytes >= 1024u * 1024u) {
    std::swprintf(buf, 64, L"%.1f MB", static_cast<double>(bytes) / (1024.0 * 1024.0));
  } else if (bytes >= 1024u) {
    std::swprintf(buf, 64, L"%.0f KB", static_cast<double>(bytes) / 1024.0);
  } else {
    std::swprintf(buf, 64, L"%llu B", static_cast<unsigned long long>(bytes));
  }
  return buf;
}

static bool asciiStartsWithCI(const std::string& s, const char* prefix) {
  size_t plen = std::strlen(prefix);
  if (s.size() < plen) return false;
  for (size_t i = 0; i < plen; ++i) {
    unsigned char a = static_cast<unsigned char>(s[i]);
    unsigned char b = static_cast<unsigned char>(prefix[i]);
    if (a >= 'A' && a <= 'Z') a = static_cast<unsigned char>(a - 'A' + 'a');
    if (b >= 'A' && b <= 'Z') b = static_cast<unsigned char>(b - 'A' + 'a');
    if (a != b) return false;
  }
  return true;
}

static int hexValCI(char ch) {
  if (ch >= '0' && ch <= '9') return ch - '0';
  if (ch >= 'a' && ch <= 'f') return ch - 'a' + 10;
  if (ch >= 'A' && ch <= 'F') return ch - 'A' + 10;
  return -1;
}

static std::string percentDecodeUtf8(const std::string& in) {
  std::string out;
  out.reserve(in.size());
  for (size_t i = 0; i < in.size(); ++i) {
    if (in[i] == '%' && i + 2 < in.size()) {
      int hi = hexValCI(in[i + 1]);
      int lo = hexValCI(in[i + 2]);
      if (hi >= 0 && lo >= 0) {
        out.push_back(static_cast<char>((hi << 4) | lo));
        i += 2;
        continue;
      }
    }
    out.push_back(in[i]);
  }
  return out;
}

// Converts a file:// URI (optionally carrying #L10-L20 or ?query anchors) to a Windows path.
static std::string fileUriToWindowsPath(const std::string& uri) {
  if (!asciiStartsWithCI(uri, "file://")) return {};
  std::string rest = uri.substr(7);
  size_t cut = rest.find_first_of("#?");
  if (cut != std::string::npos) rest.resize(cut);
  rest = percentDecodeUtf8(rest);
  if (asciiStartsWithCI(rest, "localhost/")) {
    rest = rest.substr(9);
  }
  std::string path;
  if (!rest.empty() && rest[0] == '/') {
    // Local path: file:///D:/foo/bar -> /D:/foo/bar -> D:\foo\bar
    if (rest.size() >= 3 && ((rest[1] >= 'A' && rest[1] <= 'Z') || (rest[1] >= 'a' && rest[1] <= 'z')) && rest[2] == ':') {
      path = rest.substr(1);
    } else {
      path = rest;
    }
  } else {
    // Authority/UNC path: file://server/share/file -> \\server\share\file
    path = "//" + rest;
  }
  for (char& ch : path) {
    if (ch == '/') ch = '\\';
  }
  return path;
}

static std::wstring getTermLogPath() {
  wchar_t buf[MAX_PATH] = {};
  if (GetEnvironmentVariableW(L"LOCALAPPDATA", buf, MAX_PATH) == 0) return L"ldq-term-viewer.log";
  std::wstring dir = std::wstring(buf) + L"\\ldq-remote";
  CreateDirectoryW(dir.c_str(), nullptr);
  return dir + L"\\ldq-term-viewer.log";
}

static void termLog(const std::string& msg) {
  SYSTEMTIME st{};
  GetLocalTime(&st);
  char prefix[40];
  std::snprintf(prefix, sizeof(prefix), "[%02u:%02u:%02u.%03u] ",
                st.wHour, st.wMinute, st.wSecond, st.wMilliseconds);
  std::ofstream f(getTermLogPath().c_str(), std::ios::binary | std::ios::app);
  if (!f) return;
  f << prefix << msg << "\r\n";
}

static uint64_t nowMs() {
  return static_cast<uint64_t>(
      std::chrono::duration_cast<std::chrono::milliseconds>(
          std::chrono::steady_clock::now().time_since_epoch())
          .count());
}

static void copyWideTrunc(wchar_t* dst, size_t cap, const std::wstring& src) {
  if (!dst || cap == 0) return;
  size_t n = std::min(src.size(), cap - 1);
  if (n > 0) std::memcpy(dst, src.data(), n * sizeof(wchar_t));
  dst[n] = L'\0';
}

struct ShellOption {
  std::string id;
  std::string label;
};

struct TabState {
  uint32_t localId = 0;
  std::string sessionId;
  std::string title = "管理员:PowerShell";
  std::string autoTitle = "管理员:PowerShell";
  std::string customTitle;
  bool hasCustomTitle = false;
  std::string shell;
  bool elevated = true;
  TabStatus status = TabStatus::Connecting;
  uint64_t lastSeq = 0;
  uint64_t replayEndSeq = 0;
  bool hasNotification = false;
  uint64_t lastAttentionMs = 0;
  uint64_t lastSoundMs = 0;
  uint64_t lastDesktopNotifyMs = 0;
  std::string lastError;
  uint64_t connectedAtMs = 0;
  uint64_t retryAtMs = 0;
  int retryAttempt = 0;
  bool killedByUser = false;
  bool openSent = false;
  int lastSentCols = 0;
  int lastSentRows = 0;
  std::string pendingAction = "create";
  std::string pendingUser;
  std::string pendingPass;
  std::string pendingDomain;
  bool pendingForceLogon = false;
  std::unique_ptr<TerminalBuffer> buf;
};

struct PendingCredAction {
  bool createAfter = false;
  std::string shell;
  bool elevated = true;
  bool forceLogon = false;
};

class TermApp {
public:
  bool run(HINSTANCE hInst,
           const std::wstring& pipeName,
           const std::string& profileId,
           const std::string& initTheme,
           bool localMode,
           const std::string& focusSessionId) {
    hInst_ = hInst;
    pipeName_ = pipeName;
    localMode_ = localMode || pipeName_.empty();
    profileId_ = profileId.empty() && localMode_ ? "__local__" : profileId;
    pendingFocusSessionId_ = focusSessionId;
    appTheme_ = (initTheme == "light") ? "light" : "dark";
    localElevated_ = isCurrentProcessElevated();
    prefs_ = loadPrefs();
    scheme_ = resolveColorScheme(prefs_.colorSchemeId, prefs_.themeOverride, appTheme_);

    if (localMode_) {
      deviceName_ = L"本机";
      routeBadge_ = L"本机";
      emptyTitle_ = L"正在启动本机托管终端...";
      emptyDesc_ = L"正在连接本机终端宿主服务...";
      if (forwardFocusToExistingLocal(focusSessionId)) {
        return true;
      }
      localMutex_ = CreateMutexW(nullptr, FALSE, kLocalInstanceMutexName);
    }

    WNDCLASSEXW wc{};
    wc.cbSize = sizeof(wc);
    wc.style = CS_DBLCLKS;
    wc.lpfnWndProc = &TermApp::wndProcStatic;
    wc.hInstance = hInst_;
    wc.hIcon = static_cast<HICON>(LoadImageW(
        hInst_, MAKEINTRESOURCEW(1), IMAGE_ICON,
        GetSystemMetrics(SM_CXICON), GetSystemMetrics(SM_CYICON), LR_DEFAULTCOLOR));
    wc.hIconSm = static_cast<HICON>(LoadImageW(
        hInst_, MAKEINTRESOURCEW(1), IMAGE_ICON,
        GetSystemMetrics(SM_CXSMICON), GetSystemMetrics(SM_CYSMICON), LR_DEFAULTCOLOR));
    wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
    wc.lpszClassName = L"LdqNativeTermWindow";
    RegisterClassExW(&wc);

    HMONITOR initMon = nullptr;
    if (prefs_.hasWinPos) {
      POINT savedPt{prefs_.winX + 40, prefs_.winY + 40};
      initMon = MonitorFromPoint(savedPt, MONITOR_DEFAULTTONEAREST);
    } else {
      POINT curPt{};
      GetCursorPos(&curPt);
      initMon = MonitorFromPoint(curPt, MONITOR_DEFAULTTOPRIMARY);
    }
    MONITORINFO initMi{};
    initMi.cbSize = sizeof(initMi);
    RECT initWork{0, 0, 1920, 1080};
    int workW = 1920, workH = 1080;
    if (initMon && GetMonitorInfoW(initMon, &initMi)) {
      initWork = initMi.rcWork;
      workW = std::max(560, static_cast<int>(initWork.right - initWork.left));
      workH = std::max(360, static_cast<int>(initWork.bottom - initWork.top));
    }
    UINT sysDpi = GetDpiForSystem();
    float initScale = static_cast<float>(sysDpi ? sysDpi : 96) / 96.0f;
    int initW = std::clamp(static_cast<int>(std::lround(prefs_.winWidthDip * initScale)),
                           static_cast<int>(std::lround(560 * initScale)), workW);
    int initH = std::clamp(static_cast<int>(std::lround(prefs_.winHeightDip * initScale)),
                           static_cast<int>(std::lround(360 * initScale)), workH);
    int initX = CW_USEDEFAULT;
    int initY = CW_USEDEFAULT;
    if (prefs_.hasWinPos) {
      const int maxX = std::max<int>(static_cast<int>(initWork.left), static_cast<int>(initWork.right) - initW);
      const int maxY = std::max<int>(static_cast<int>(initWork.top), static_cast<int>(initWork.bottom) - initH);
      initX = std::clamp(prefs_.winX, static_cast<int>(initWork.left), maxX);
      initY = std::clamp(prefs_.winY, static_cast<int>(initWork.top), maxY);
    }

    hwnd_ = CreateWindowExW(
        0, wc.lpszClassName, localMode_ ? L"LDQ 本机终端" : L"LDQ 远程终端",
        WS_OVERLAPPEDWINDOW | WS_CLIPCHILDREN,
        initX, initY, initW, initH,
        nullptr, nullptr, hInst_, this);
    if (!hwnd_) {
      if (localMutex_) { CloseHandle(localMutex_); localMutex_ = nullptr; }
      return false;
    }
    if (localMode_) {
      SetPropW(hwnd_, kLocalWindowPropName, reinterpret_cast<HANDLE>(1));
      ChangeWindowMessageFilterEx(hwnd_, WM_COPYDATA, MSGFLT_ALLOW, nullptr);
    }

    applyDwmTheme(true);
    // Force initial WM_NCCALCSIZE recalculation so the default caption bar never paints on first show.
    SetWindowPos(hwnd_, nullptr, 0, 0, 0, 0,
                 SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);

    UINT dpi = GetDpiForWindow(hwnd_);
    float winScale = static_cast<float>(dpi ? dpi : 96) / 96.0f;
    HMONITOR winMon = MonitorFromWindow(hwnd_, MONITOR_DEFAULTTONEAREST);
    MONITORINFO winMi{};
    winMi.cbSize = sizeof(winMi);
    if (GetMonitorInfoW(winMon, &winMi)) {
      int wMax = std::max(560, static_cast<int>(winMi.rcWork.right - winMi.rcWork.left));
      int hMax = std::max(360, static_cast<int>(winMi.rcWork.bottom - winMi.rcWork.top));
      int targetW = std::clamp(static_cast<int>(std::lround(prefs_.winWidthDip * winScale)),
                               static_cast<int>(std::lround(560 * winScale)), wMax);
      int targetH = std::clamp(static_cast<int>(std::lround(prefs_.winHeightDip * winScale)),
                               static_cast<int>(std::lround(360 * winScale)), hMax);
      if (prefs_.hasWinPos) {
        const int maxX = std::max<int>(static_cast<int>(winMi.rcWork.left), static_cast<int>(winMi.rcWork.right) - targetW);
        const int maxY = std::max<int>(static_cast<int>(winMi.rcWork.top), static_cast<int>(winMi.rcWork.bottom) - targetH);
        const int targetX = std::clamp(prefs_.winX, static_cast<int>(winMi.rcWork.left), maxX);
        const int targetY = std::clamp(prefs_.winY, static_cast<int>(winMi.rcWork.top), maxY);
        if (std::abs(targetW - initW) > 1 || std::abs(targetH - initH) > 1 ||
            targetX != initX || targetY != initY) {
          SetWindowPos(hwnd_, nullptr, targetX, targetY, targetW, targetH,
                       SWP_NOZORDER | SWP_NOACTIVATE);
        }
      } else if (std::abs(targetW - initW) > 1 || std::abs(targetH - initH) > 1) {
        SetWindowPos(hwnd_, nullptr, 0, 0, targetW, targetH,
                     SWP_NOMOVE | SWP_NOZORDER | SWP_NOACTIVATE);
      }
    }

    renderer_.init(hwnd_);
    renderer_.updateDpi(dpi ? dpi : 96);
    DragAcceptFiles(hwnd_, TRUE);
    ChangeWindowMessageFilterEx(hwnd_, WM_DROPFILES, MSGFLT_ALLOW, nullptr);
    ChangeWindowMessageFilterEx(hwnd_, 0x0049 /* WM_COPYGLOBALDATA */, MSGFLT_ALLOW, nullptr);
    renderer_.updateFonts(prefs_.fontSizePt, prefs_.termFontLatin, prefs_.termFontCjk,
                          prefs_.lineHeight, prefs_.cellWidth);
    RECT rc{};
    GetClientRect(hwnd_, &rc);
    renderer_.resize(static_cast<UINT>(rc.right - rc.left), static_cast<UINT>(rc.bottom - rc.top));

    SetTimer(hwnd_, kTimerBlink, 530, nullptr);
    SetTimer(hwnd_, kTimerAnim, 60, nullptr);
    SetTimer(hwnd_, kTimerBgSync, 4000, nullptr);
    SetTimer(hwnd_, kTimerReconnect, 250, nullptr);

    ShowWindow(hwnd_, prefs_.winMaximized ? SW_SHOWMAXIMIZED : SW_SHOW);
    UpdateWindow(hwnd_);
    SetForegroundWindow(hwnd_);
    windowReady_ = true;

    if (localMode_ && pipeName_.empty()) {
      std::wstring hostExe = findLocalTermHostExe();
      if (hostExe.empty()) {
        emptyTitle_ = L"未找到本机终端宿主程序";
        emptyDesc_ = L"请确认 ldq-term-host.exe 与本程序位于同一目录。";
        emptyShowRetry_ = false;
        showEmptyCard_ = true;
        repaint();
      } else {
        std::wstring localPipe = makeLocalPipeName();
        if (!spawnLocalTermHostBridge(hostExe, localPipe, appTheme_, pendingFocusSessionId_)) {
          emptyTitle_ = L"启动本机终端宿主失败";
          emptyDesc_ = L"无法运行 ldq-term-host.exe serve-ui，请检查文件权限或杀毒软件拦截。";
          emptyShowRetry_ = false;
          showEmptyCard_ = true;
          repaint();
        } else {
          pipeName_ = localPipe;
        }
      }
    }

    if (!pipeName_.empty()) {
      if (!pipe_.connect(pipeName_, hwnd_, 10000)) {
        emptyTitle_ = localMode_ ? L"无法连接本机终端宿主" : L"无法连接到主进程终端通道";
        emptyDesc_ = localMode_
                         ? L"本机终端宿主进程未及时就绪，请重新打开本窗口。"
                         : L"请从 LDQ 远程主界面重新打开终端窗口。";
        emptyShowRetry_ = false;
        showEmptyCard_ = true;
        repaint();
      }
    }

    MSG msg{};
    while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
      if (credHwnd_ && IsDialogMessageW(credHwnd_, &msg)) {
        if (msg.message == WM_KEYDOWN && msg.wParam == VK_ESCAPE) {
          closeCredDialog();
        }
        continue;
      }
      TranslateMessage(&msg);
      DispatchMessageW(&msg);
    }

    closeRenameEdit(false);
    destroyFontSearchEdit();
    closeCredDialog();
    pipe_.close();
    if (localMutex_) {
      CloseHandle(localMutex_);
      localMutex_ = nullptr;
    }
    return true;
  }

private:
  static LRESULT CALLBACK wndProcStatic(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    TermApp* self = nullptr;
    if (msg == WM_NCCREATE) {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<TermApp*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      self->hwnd_ = hwnd;
    } else {
      self = reinterpret_cast<TermApp*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    }
    return self ? self->wndProc(hwnd, msg, wp, lp) : DefWindowProcW(hwnd, msg, wp, lp);
  }

  static LRESULT CALLBACK editSubclassProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    auto* self = reinterpret_cast<TermApp*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    if (msg == WM_KEYDOWN) {
      if (wp == VK_RETURN) {
        if (self) self->closeRenameEdit(true);
        return 0;
      }
      if (wp == VK_ESCAPE) {
        if (self) self->closeRenameEdit(false);
        return 0;
      }
    } else if (msg == WM_KILLFOCUS) {
      if (self) self->closeRenameEdit(true);
      return 0;
    }
    WNDPROC orig = self ? self->origEditProc_ : nullptr;
    return orig ? CallWindowProcW(orig, hwnd, msg, wp, lp) : DefWindowProcW(hwnd, msg, wp, lp);
  }

  static LRESULT CALLBACK fontSearchEditProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    auto* self = reinterpret_cast<TermApp*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    if (msg == WM_KEYDOWN && self) {
      if (wp == VK_ESCAPE) {
        if (!self->fontSearchQuery_.empty()) {
          SetWindowTextW(hwnd, L"");
        } else {
          self->closePanel();
          self->repaint();
        }
        return 0;
      }
      if (wp == VK_RETURN) return 0;
    } else if (msg == WM_CHAR) {
      if (wp == L'\r' || wp == L'\n') return 0;
    } else if (msg == WM_MOUSEWHEEL && self && self->hwnd_) {
      SendMessageW(self->hwnd_, WM_MOUSEWHEEL, wp, lp);
      return 0;
    } else if (msg == WM_PAINT && self && wp == 0) {
      WNDPROC orig = self->origFontSearchProc_;
      LRESULT res = orig ? CallWindowProcW(orig, hwnd, msg, wp, lp) : DefWindowProcW(hwnd, msg, wp, lp);
      if (GetWindowTextLengthW(hwnd) == 0) {
        bool composing = false;
        if (HIMC himc = ImmGetContext(hwnd)) {
          composing = ImmGetCompositionStringW(himc, GCS_COMPSTR, nullptr, 0) > 0;
          ImmReleaseContext(hwnd, himc);
        }
        if (!composing) {
          HDC hdc = GetDC(hwnd);
          if (hdc) {
            RECT rc{};
            GetClientRect(hwnd, &rc);
            rc.left += 1;
            uint32_t cBg = 0, cFg = 0, cMuted = 0;
            TermRenderer::getPanelSearchColors(self->appTheme_ == "light", cBg, cFg, cMuted);
            HFONT oldF = self->fontSearchFont_
                             ? static_cast<HFONT>(SelectObject(hdc, self->fontSearchFont_))
                             : nullptr;
            int oldBk = SetBkMode(hdc, TRANSPARENT);
            COLORREF oldCol = SetTextColor(hdc, rgbToColorRef(cMuted));
            DrawTextW(hdc, L"搜索字体名称...", -1, &rc,
                      DT_SINGLELINE | DT_VCENTER | DT_LEFT | DT_NOPREFIX | DT_END_ELLIPSIS);
            SetTextColor(hdc, oldCol);
            SetBkMode(hdc, oldBk);
            if (oldF) SelectObject(hdc, oldF);
            ReleaseDC(hwnd, hdc);
          }
        }
      }
      return res;
    }
    WNDPROC orig = self ? self->origFontSearchProc_ : nullptr;
    return orig ? CallWindowProcW(orig, hwnd, msg, wp, lp) : DefWindowProcW(hwnd, msg, wp, lp);
  }

  static LRESULT CALLBACK credWndProcStatic(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    TermApp* self = nullptr;
    if (msg == WM_NCCREATE) {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<TermApp*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
    } else {
      self = reinterpret_cast<TermApp*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    }
    if (!self) return DefWindowProcW(hwnd, msg, wp, lp);
    if (msg == WM_COMMAND) {
      int id = LOWORD(wp);
      if (id == kIdCredOk) { self->submitCredDialog(); return 0; }
      if (id == kIdCredCancel) { self->closeCredDialog(); return 0; }
      if (id == kIdCredClear) { self->clearSavedCreds(); return 0; }
    } else if (msg == WM_CLOSE) {
      self->closeCredDialog();
      return 0;
    } else if (msg == WM_DESTROY) {
      self->credHwnd_ = nullptr;
      EnableWindow(self->hwnd_, TRUE);
      SetFocus(self->hwnd_);
      return 0;
    }
    return DefWindowProcW(hwnd, msg, wp, lp);
  }

  void saveWindowSize() {
    if (!hwnd_ || !windowReady_) return;
    WINDOWPLACEMENT wp{};
    wp.length = sizeof(wp);
    if (!GetWindowPlacement(hwnd_, &wp)) return;
    if (wp.showCmd == SW_SHOWMINIMIZED) return;
    bool zoomed = (wp.showCmd == SW_SHOWMAXIMIZED) || (IsZoomed(hwnd_) != FALSE);
    float s = renderer_.dpiScale();
    if (s <= 0.1f) s = 1.0f;
    int nextW = prefs_.winWidthDip;
    int nextH = prefs_.winHeightDip;
    bool nextHasPos = prefs_.hasWinPos;
    int nextX = prefs_.winX;
    int nextY = prefs_.winY;
    if (!zoomed) {
      RECT wr{};
      if (GetWindowRect(hwnd_, &wr)) {
        nextW = std::clamp(static_cast<int>(std::lround((wr.right - wr.left) / s)), 560, 4096);
        nextH = std::clamp(static_cast<int>(std::lround((wr.bottom - wr.top) / s)), 360, 2160);
        nextX = std::clamp(static_cast<int>(wr.left), -32768, 32768);
        nextY = std::clamp(static_cast<int>(wr.top), -32768, 32768);
        nextHasPos = true;
      }
    } else {
      int nw = wp.rcNormalPosition.right - wp.rcNormalPosition.left;
      int nh = wp.rcNormalPosition.bottom - wp.rcNormalPosition.top;
      if (nw > 0 && nh > 0) {
        nextW = std::clamp(static_cast<int>(std::lround(nw / s)), 560, 4096);
        nextH = std::clamp(static_cast<int>(std::lround(nh / s)), 360, 2160);
        HMONITOR mon = MonitorFromRect(&wp.rcNormalPosition, MONITOR_DEFAULTTONEAREST);
        MONITORINFO mi{};
        mi.cbSize = sizeof(mi);
        int offX = 0, offY = 0;
        if (mon && GetMonitorInfoW(mon, &mi)) {
          offX = static_cast<int>(mi.rcWork.left - mi.rcMonitor.left);
          offY = static_cast<int>(mi.rcWork.top - mi.rcMonitor.top);
        }
        nextX = std::clamp(static_cast<int>(wp.rcNormalPosition.left) + offX, -32768, 32768);
        nextY = std::clamp(static_cast<int>(wp.rcNormalPosition.top) + offY, -32768, 32768);
        nextHasPos = true;
      }
    }
    if (nextW != prefs_.winWidthDip || nextH != prefs_.winHeightDip || zoomed != prefs_.winMaximized ||
        nextHasPos != prefs_.hasWinPos || nextX != prefs_.winX || nextY != prefs_.winY) {
      prefs_.winWidthDip = nextW;
      prefs_.winHeightDip = nextH;
      prefs_.winMaximized = zoomed;
      prefs_.hasWinPos = nextHasPos;
      prefs_.winX = nextX;
      prefs_.winY = nextY;
      savePrefs(prefs_);
    }
  }

  void applyDwmTheme(bool force = true) {
    if (!hwnd_) return;
    const bool zoomed = (IsZoomed(hwnd_) != FALSE);
    const bool isLight = scheme_.isLight;
    const COLORREF captionCol = rgbToColorRef(scheme_.stripBg);
    constexpr DWORD kDwmNcRenderingPolicy = 2;
    constexpr DWORD kDwmUseImmersiveDarkMode = 20;
    constexpr DWORD kDwmWindowCornerPref = 33;
    constexpr DWORD kDwmBorderColor = 34;
    constexpr DWORD kDwmCaptionColor = 35;
    constexpr DWORD kDwmTextColor = 36;
    constexpr DWORD kDwmNcPolicyEnabled = 2;
    constexpr DWORD kDwmCornerDoNotRound = 1;
    constexpr DWORD kDwmCornerRound = 2;
    constexpr COLORREF kDwmColorNone = static_cast<COLORREF>(0xFFFFFFFEu);

    const COLORREF borderCol = zoomed
                                   ? kDwmColorNone
                                   : (isLight ? RGB(209, 213, 219) : RGB(46, 46, 54));
    if (!force && lastDwmApplied_ && lastDwmZoomed_ == zoomed &&
        lastDwmCaptionCol_ == captionCol && lastDwmBorderCol_ == borderCol) {
      return;
    }
    lastDwmApplied_ = true;
    lastDwmZoomed_ = zoomed;
    lastDwmCaptionCol_ = captionCol;
    lastDwmBorderCol_ = borderCol;

    DWORD ncPolicy = kDwmNcPolicyEnabled;
    DwmSetWindowAttribute(hwnd_, kDwmNcRenderingPolicy, &ncPolicy, sizeof(ncPolicy));
    BOOL dark = isLight ? FALSE : TRUE;
    DwmSetWindowAttribute(hwnd_, kDwmUseImmersiveDarkMode, &dark, sizeof(dark));
    DWORD corner = zoomed ? kDwmCornerDoNotRound : kDwmCornerRound;
    DwmSetWindowAttribute(hwnd_, kDwmWindowCornerPref, &corner, sizeof(corner));
    DwmSetWindowAttribute(hwnd_, kDwmCaptionColor, &captionCol, sizeof(captionCol));
    COLORREF textCol = rgbToColorRef(scheme_.textPrimary);
    DwmSetWindowAttribute(hwnd_, kDwmTextColor, &textCol, sizeof(textCol));
    DwmSetWindowAttribute(hwnd_, kDwmBorderColor, &borderCol, sizeof(borderCol));

    // Only extend a 1px DWM glass margin while restored (for native drop shadow);
    // keep margins at zero when maximized so DWM never leaves a transparent edge strip.
    MARGINS margins = zoomed ? MARGINS{0, 0, 0, 0} : MARGINS{0, 0, 0, 1};
    DwmExtendFrameIntoClientArea(hwnd_, &margins);
  }

  void resetCursorBlink() {
    cursorBlinkOn_ = true;
    if (hwnd_) SetTimer(hwnd_, kTimerBlink, 530, nullptr);
  }

  void showToast(const std::wstring& msg) {
    toastText_ = msg;
    SetTimer(hwnd_, kTimerToast, 2600, nullptr);
    repaint();
  }

  void repaint() {
    if (hwnd_) InvalidateRect(hwnd_, nullptr, FALSE);
  }

  TabState* getTab(uint32_t localId) {
    for (auto& t : tabs_) {
      if (t->localId == localId) return t.get();
    }
    return nullptr;
  }

  TabState* getActiveTab() {
    return getTab(activeTabId_);
  }

  static int contrastBoostModeFromString(const std::string& s) {
    if (s == "off") return 0;
    if (s == "high") return 2;
    return 1;
  }

  std::unique_ptr<TerminalBuffer> makeBufferForTab(uint32_t localId) {
    int cols = 80, rows = 24;
    renderer_.calcGridSize(cols, rows);
    auto buf = std::make_unique<TerminalBuffer>(cols, rows, scheme_);
    buf->setContrastBoostMode(contrastBoostModeFromString(prefs_.contrastBoost));
    buf->setOutputCallback([this, localId](const char* s, size_t len) {
      auto* t = getTab(localId);
      if (t && t->status == TabStatus::Connected) {
        pipe_.sendTabInput(localId, s, len);
      }
    });
    buf->setTitleCallback([this, localId](const std::string& next) {
      auto* t = getTab(localId);
      if (!t || t->hasCustomTitle || next.empty()) return;
      std::string resolved = normalizeAutoTitle(next);
      t->autoTitle = resolved;
      t->title = resolved;
      if (t->localId == activeTabId_) updateWindowTitle();
      repaint();
    });
    buf->setClipboardCallback([this](int mask, const std::string& utf8) {
      if (utf8.empty()) return;
      if (mask == 0 || (mask & (VTERM_SELECTION_CLIPBOARD | VTERM_SELECTION_SELECT)) != 0) {
        setClipboardUtf8(hwnd_, utf8);
      }
    });
    buf->setNotificationCallback([this, localId](const TermNotification& n) {
      handleTabNotification(localId, n);
    });
    return buf;
  }

  void stopWindowFlash() {
    if (!hwnd_) return;
    FLASHWINFO fwi{};
    fwi.cbSize = sizeof(fwi);
    fwi.hwnd = hwnd_;
    fwi.dwFlags = FLASHW_STOP;
    FlashWindowEx(&fwi);
  }

  void removeTrayNotifyIcon() {
    if (hwnd_) KillTimer(hwnd_, kTimerTrayCleanup);
    if (!trayNotifyAdded_ || !hwnd_) {
      trayNotifyAdded_ = false;
      trayNotifyTabId_ = 0;
      return;
    }
    NOTIFYICONDATAW nid{};
    nid.cbSize = sizeof(nid);
    nid.hWnd = hwnd_;
    nid.uID = kTrayNotifyIconId;
    Shell_NotifyIconW(NIM_DELETE, &nid);
    trayNotifyAdded_ = false;
    trayNotifyTabId_ = 0;
  }

  void showDesktopBalloonNotification(TabState* tab, const std::wstring& title, const std::wstring& body) {
    if (!hwnd_ || !tab) return;
    NOTIFYICONDATAW nid{};
    nid.cbSize = sizeof(nid);
    nid.hWnd = hwnd_;
    nid.uID = kTrayNotifyIconId;
    nid.uCallbackMessage = WM_TERM_TRAY_NOTIFY;
    nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_INFO;
    HICON icon = reinterpret_cast<HICON>(SendMessageW(hwnd_, WM_GETICON, ICON_SMALL, 0));
    if (!icon) icon = reinterpret_cast<HICON>(GetClassLongPtrW(hwnd_, GCLP_HICONSM));
    if (!icon) icon = LoadIconW(nullptr, IDI_APPLICATION);
    nid.hIcon = icon;
    copyWideTrunc(nid.szTip, sizeof(nid.szTip) / sizeof(nid.szTip[0]), L"LDQ 终端");
    copyWideTrunc(nid.szInfoTitle, sizeof(nid.szInfoTitle) / sizeof(nid.szInfoTitle[0]), title);
    copyWideTrunc(nid.szInfo, sizeof(nid.szInfo) / sizeof(nid.szInfo[0]), body);
    nid.dwInfoFlags = NIIF_INFO | NIIF_RESPECT_QUIET_TIME | (prefs_.notifySound ? 0u : NIIF_NOSOUND);

    if (!trayNotifyAdded_) {
      if (Shell_NotifyIconW(NIM_ADD, &nid)) {
        trayNotifyAdded_ = true;
        nid.uVersion = NOTIFYICON_VERSION_4;
        Shell_NotifyIconW(NIM_SETVERSION, &nid);
      }
    } else {
      if (!Shell_NotifyIconW(NIM_MODIFY, &nid)) {
        if (Shell_NotifyIconW(NIM_ADD, &nid)) {
          nid.uVersion = NOTIFYICON_VERSION_4;
          Shell_NotifyIconW(NIM_SETVERSION, &nid);
        }
      }
    }
    trayNotifyTabId_ = tab->localId;
    SetTimer(hwnd_, kTimerTrayCleanup, 20000, nullptr);
  }

  void handleTabNotification(uint32_t localId, const TermNotification& n) {
    if (!hwnd_ || !prefs_.notifyEnabled) return;
    if (n.kind == TermNotificationKind::Bell && !prefs_.notifyOnBell) return;
    auto* t = getTab(localId);
    if (!t) return;

    const bool isActiveTab = (localId == activeTabId_);
    const bool isWindowFocused = focused_ && (GetForegroundWindow() == hwnd_) && !IsIconic(hwnd_);
    const uint64_t now = nowMs();

    // 1. Inactive tab unread indicator
    if (!isActiveTab && prefs_.notifyTabBadge) {
      if (!t->hasNotification) {
        t->hasNotification = true;
        repaint();
      }
    }

    // 2. Taskbar icon flash when window is unfocused
    if (!isWindowFocused && prefs_.notifyAttention) {
      if (now - t->lastAttentionMs >= 1500) {
        t->lastAttentionMs = now;
        FLASHWINFO fwi{};
        fwi.cbSize = sizeof(fwi);
        fwi.hwnd = hwnd_;
        fwi.dwFlags = FLASHW_TRAY | FLASHW_TIMERNOFG;
        fwi.uCount = 0;
        fwi.dwTimeout = 0;
        FlashWindowEx(&fwi);
      }
    }

    // 3. System desktop notification (Action Center / balloon) for OSC 9/99/777
    bool sentBalloonWithSound = false;
    if (n.kind != TermNotificationKind::Bell && prefs_.notifyDesktop && (!isWindowFocused || !isActiveTab)) {
      if (now - t->lastDesktopNotifyMs >= 3000) {
        t->lastDesktopNotifyMs = now;
        std::wstring tabLabel = utf8ToWideStr(t->title);
        if (tabLabel.empty()) tabLabel = localMode_ ? L"本机终端" : deviceName_;
        if (!localMode_ && !deviceName_.empty() && tabLabel.find(deviceName_) == std::wstring::npos) {
          tabLabel += L" · " + deviceName_;
        }
        std::wstring nTitle = utf8ToWideStr(n.title);
        std::wstring nBody = utf8ToWideStr(n.body);
        std::wstring summary;
        std::wstring body;
        if (!nTitle.empty() && !nBody.empty()) {
          summary = nTitle;
          body = nBody;
        } else if (!nBody.empty()) {
          summary = tabLabel;
          body = nBody;
        } else if (!nTitle.empty()) {
          summary = tabLabel;
          body = nTitle;
        } else {
          summary = tabLabel;
          body = L"终端有新通知";
        }
        showDesktopBalloonNotification(t, summary, body);
        if (prefs_.notifySound) sentBalloonWithSound = true;
      }
    }

    // 4. Optional sound (avoid double-beep if balloon already played sound)
    if (prefs_.notifySound && !sentBalloonWithSound && (!isWindowFocused || !isActiveTab)) {
      if (now - t->lastSoundMs >= 1200) {
        t->lastSoundMs = now;
        MessageBeep(MB_OK);
      }
    }
  }

  bool defaultNewTabElevated() const {
    if (localMode_) return localElevated_;
    return !isDarwinHost();
  }

  void applyPendingFocusSession() {
    if (pendingFocusSessionId_.empty()) return;
    for (const auto& t : tabs_) {
      if (t->sessionId == pendingFocusSessionId_) {
        pendingFocusSessionId_.clear();
        activateTab(t->localId);
        return;
      }
    }
  }

  void bringTermWindowToFront() {
    if (!hwnd_ || !IsWindow(hwnd_)) return;
    if (IsIconic(hwnd_)) {
      ShowWindow(hwnd_, SW_RESTORE);
    } else if (!IsWindowVisible(hwnd_)) {
      ShowWindow(hwnd_, SW_SHOW);
    }

    if (GetForegroundWindow() != hwnd_) {
      const DWORD curTid = GetCurrentThreadId();
      const HWND fgHwnd = GetForegroundWindow();
      const DWORD fgTid = fgHwnd ? GetWindowThreadProcessId(fgHwnd, nullptr) : 0;
      const bool attached = (fgTid != 0 && fgTid != curTid) && AttachThreadInput(curTid, fgTid, TRUE);
      BringWindowToTop(hwnd_);
      SetForegroundWindow(hwnd_);
      if (attached) {
        AttachThreadInput(curTid, fgTid, FALSE);
      }
    }

    if (GetForegroundWindow() != hwnd_) {
      SetWindowPos(hwnd_, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
      SetWindowPos(hwnd_, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
      BringWindowToTop(hwnd_);
      SetForegroundWindow(hwnd_);
    }
  }

  void focusOrQueueSession(const std::string& sid) {
    bringTermWindowToFront();
    if (sid.empty()) return;
    for (const auto& t : tabs_) {
      if (t->sessionId == sid) {
        pendingFocusSessionId_.clear();
        activateTab(t->localId);
        return;
      }
    }
    pendingFocusSessionId_ = sid;
    if (initSyncDone_ && !pipeDisconnected_) {
      requestSyncSessions(true);
    }
  }

  void updateWindowTitle() {
    auto* act = getActiveTab();
    std::wstring wt = localMode_ ? L"LDQ 本机终端" : L"LDQ 远程终端";
    if (act) {
      std::wstring tabTitle = utf8ToWideStr(act->title);
      if (!deviceName_.empty() && !tabTitle.empty()) {
        wt = deviceName_ + L" - " + tabTitle;
      } else if (!deviceName_.empty()) {
        wt = deviceName_;
      } else if (!tabTitle.empty()) {
        wt = tabTitle;
      }
    } else if (!deviceName_.empty()) {
      wt = deviceName_ + (localMode_ ? L" - LDQ 本机终端" : L" - LDQ 远程终端");
    }
    if (wt != lastWindowTitle_) {
      lastWindowTitle_ = wt;
      SetWindowTextW(hwnd_, wt.c_str());
    }
  }

  void sendOpenTab(TabState* tab) {
    if (!tab || tab->sessionId.empty() && tab->pendingAction == "attach") return;
    int cols = 80, rows = 24;
    renderer_.calcGridSize(cols, rows);
    if (tab->buf) tab->buf->resize(cols, rows);

    auto obj = ldq::json::Value::object();
    obj.objVal["localId"] = ldq::json::Value::number(tab->localId);
    obj.objVal["action"] = ldq::json::Value::string(tab->pendingAction);
    obj.objVal["sessionId"] = ldq::json::Value::string(tab->sessionId);
    obj.objVal["shell"] = ldq::json::Value::string(tab->shell);
    obj.objVal["cols"] = ldq::json::Value::number(cols);
    obj.objVal["rows"] = ldq::json::Value::number(rows);
    obj.objVal["elevated"] = ldq::json::Value::boolean(tab->elevated);
    obj.objVal["lastSeq"] = ldq::json::Value::number(static_cast<double>(tab->lastSeq));
    obj.objVal["useSavedCreds"] = ldq::json::Value::boolean(true);
    if (!tab->pendingUser.empty() && !tab->pendingPass.empty()) {
      obj.objVal["username"] = ldq::json::Value::string(tab->pendingUser);
      obj.objVal["password"] = ldq::json::Value::string(tab->pendingPass);
      obj.objVal["domain"] = ldq::json::Value::string(tab->pendingDomain);
    }
    obj.objVal["forceLogon"] = ldq::json::Value::boolean(tab->pendingForceLogon);
    tab->openSent = true;
    tab->lastSentCols = cols;
    tab->lastSentRows = rows;
    pipe_.sendJson(kMsgOpenTab, ldq::json::stringify(obj));
  }

  TabState* createTab(const std::string& action, const std::string& sessionId, const std::string& shell,
                      bool elevated, const std::string& title, bool hasCustom, bool activate,
                      TabStatus initStatus, const std::string& user = "", const std::string& pass = "",
                      const std::string& domain = "", bool forceLogon = false) {
    auto t = std::make_unique<TabState>();
    t->localId = nextLocalId_++;
    t->sessionId = sessionId;
    t->shell = shell;
    t->elevated = elevated;
    std::string fallback = formatDefaultTitle(defaultShellLabel(), elevated);
    bool isCustom = hasCustom && !title.empty();
    t->title = title.empty() ? fallback : (isCustom ? title : normalizeAutoTitle(title));
    t->autoTitle = isCustom ? fallback : t->title;
    t->hasCustomTitle = isCustom;
    if (t->hasCustomTitle) t->customTitle = t->title;
    t->status = initStatus;
    t->pendingAction = action;
    t->pendingUser = user;
    t->pendingPass = pass;
    t->pendingDomain = domain;
    t->pendingForceLogon = forceLogon;
    t->buf = makeBufferForTab(t->localId);
    TabState* ptr = t.get();
    tabs_.push_back(std::move(t));
    if (activate) {
      tabScrollX_ = 1e9f; // Clamped to tabMaxScrollX_ on next frame so newly created tab is visible.
      activateTab(ptr->localId);
    }
    if (initStatus != TabStatus::Detached) {
      showEmptyCard_ = false;
      sendOpenTab(ptr);
    }
    repaint();
    return ptr;
  }

  void scrollTabStripBy(float dx) {
    float maxX = renderer_.tabMaxScrollX();
    if (maxX <= 0.5f) {
      tabScrollX_ = 0.0f;
      return;
    }
    float next = std::clamp(tabScrollX_ + dx, 0.0f, maxX);
    if (std::abs(next - tabScrollX_) > 0.1f) {
      tabScrollX_ = next;
      repaint();
    }
  }

  void ensureActiveTabVisible() {
    float maxX = renderer_.tabMaxScrollX();
    if (maxX <= 0.5f) {
      tabScrollX_ = 0.0f;
      return;
    }
    size_t idx = tabs_.size();
    for (size_t i = 0; i < tabs_.size(); ++i) {
      if (tabs_[i]->localId == activeTabId_) { idx = i; break; }
    }
    if (idx >= tabs_.size()) return;
    float left = 0.0f, right = 0.0f, viewL = 0.0f, viewR = 0.0f;
    if (!renderer_.tabIndexVisibleRange(idx, left, right, viewL, viewR)) return;
    float viewW = viewR - viewL;
    float tabW = right - left;
    float relLeft = static_cast<float>(idx) * tabW;
    float relRight = relLeft + tabW;
    if (relLeft < tabScrollX_) {
      tabScrollX_ = std::clamp(relLeft, 0.0f, maxX);
    } else if (relRight > tabScrollX_ + viewW) {
      tabScrollX_ = std::clamp(relRight - viewW, 0.0f, maxX);
    } else {
      tabScrollX_ = std::clamp(tabScrollX_, 0.0f, maxX);
    }
  }

  void claimActiveTabSize(bool force = false) {
    auto* t = getActiveTab();
    if (!t || t->status != TabStatus::Connected || !t->buf || IsIconic(hwnd_)) return;
    if (renderer_.viewWidthDip() < 60.0f || renderer_.viewHeightDip() < 60.0f) return;
    uint64_t now = nowMs();
    if (!force && (now - lastClaimMs_) < 400) return;
    lastClaimMs_ = now;
    int cols = 80, rows = 24;
    renderer_.calcGridSize(cols, rows);
    if (t->buf->cols() != cols || t->buf->rows() != rows) {
      t->buf->resize(cols, rows);
    }
    t->lastSentCols = cols;
    t->lastSentRows = rows;
    pipe_.sendTabResize(t->localId, static_cast<uint16_t>(cols), static_cast<uint16_t>(rows));
  }

  void activateTab(uint32_t localId) {
    auto* t = getTab(localId);
    if (!t) return;
    if (pasteModal_.open && pasteModal_.tabId != localId) {
      closePasteConfirmModal();
    }
    t->hasNotification = false;
    if (trayNotifyTabId_ == localId) removeTrayNotifyIcon();
    activeTabId_ = localId;
    showEmptyCard_ = false;
    if (t->status == TabStatus::Detached && !t->sessionId.empty()) {
      t->status = TabStatus::Connecting;
      t->pendingAction = "attach";
      t->lastError.clear();
      sendOpenTab(t);
    } else if (t->status == TabStatus::Connected && t->buf && !IsIconic(hwnd_)) {
      claimActiveTabSize(true);
    }
    ensureActiveTabVisible();
    updateWindowTitle();
    updateImePosition();
    repaint();
  }

  void cycleTab(int delta) {
    if (tabs_.size() <= 1) return;
    size_t idx = 0;
    for (size_t i = 0; i < tabs_.size(); ++i) {
      if (tabs_[i]->localId == activeTabId_) { idx = i; break; }
    }
    size_t next = (idx + tabs_.size() + static_cast<size_t>(delta % static_cast<int>(tabs_.size()))) % tabs_.size();
    activateTab(tabs_[next]->localId);
  }

  void removeTabLocal(uint32_t localId, bool closeWindowIfEmpty) {
    size_t idx = tabs_.size();
    for (size_t i = 0; i < tabs_.size(); ++i) {
      if (tabs_[i]->localId == localId) { idx = i; break; }
    }
    if (idx >= tabs_.size()) return;
    if (editingTabId_ == localId) closeRenameEdit(false);
    if (pasteModal_.open && pasteModal_.tabId == localId) closePasteConfirmModal();
    if (trayNotifyTabId_ == localId) removeTrayNotifyIcon();
    tabs_.erase(tabs_.begin() + static_cast<ptrdiff_t>(idx));
    if (tabs_.empty()) {
      activeTabId_ = 0;
      if (closeWindowIfEmpty) {
        PostMessageW(hwnd_, WM_CLOSE, 0, 0);
        return;
      }
      repaint();
      return;
    }
    if (activeTabId_ == localId) {
      size_t nextIdx = std::min(idx, tabs_.size() - 1);
      activateTab(tabs_[nextIdx]->localId);
    } else {
      repaint();
    }
  }

  void closeAndKillTab(uint32_t localId) {
    auto* t = getTab(localId);
    if (!t) return;
    t->killedByUser = true;
    if (!t->sessionId.empty()) recentlyKilled_.insert(t->sessionId);
    auto obj = ldq::json::Value::object();
    obj.objVal["localId"] = ldq::json::Value::number(localId);
    obj.objVal["sessionId"] = ldq::json::Value::string(t->sessionId);
    pipe_.sendJson(kMsgTabKill, ldq::json::stringify(obj));
    removeTabLocal(localId, true);
  }

  void scheduleTabReconnect(TabState* t, const std::string& err) {
    if (!t || t->killedByUser || t->sessionId.empty() || t->status == TabStatus::Exited || t->status == TabStatus::Error) {
      return;
    }
    uint64_t now = nowMs();
    if (t->connectedAtMs > 0 && now - t->connectedAtMs >= 3000) {
      t->retryAttempt = 0;
    }
    t->connectedAtMs = 0;
    t->lastSentCols = 0;
    t->lastSentRows = 0;
    if (!err.empty()) t->lastError = err;
    int idx = std::clamp(t->retryAttempt, 0, static_cast<int>(sizeof(kAttachBackoffMs) / sizeof(kAttachBackoffMs[0])) - 1);
    t->retryAtMs = now + kAttachBackoffMs[idx];
    t->retryAttempt = std::min(10, t->retryAttempt + 1);
    t->status = TabStatus::Reconnecting;
    t->pendingAction = "attach";
    repaint();
  }

  void scheduleLocalBridgeReconnect() {
    if (!localMode_ || !pipeDisconnected_) return;
    static constexpr uint64_t kBridgeBackoffMs[] = {300, 800, 1500, 2500, 4000};
    if (localBridgeRetryAttempt_ >= 10) {
      localBridgeRetryAtMs_ = 0;
      repaint();
      return;
    }
    int idx = std::clamp(localBridgeRetryAttempt_, 0,
                         static_cast<int>(sizeof(kBridgeBackoffMs) / sizeof(kBridgeBackoffMs[0])) - 1);
    localBridgeRetryAtMs_ = nowMs() + kBridgeBackoffMs[idx];
    localBridgeRetryAttempt_++;
    repaint();
  }

  bool reconnectLocalBridge() {
    if (!localMode_ || !pipeDisconnected_) return false;
    std::wstring hostExe = findLocalTermHostExe();
    if (hostExe.empty()) {
      termLog("[pipe] local bridge recovery failed: ldq-term-host.exe not found");
      scheduleLocalBridgeReconnect();
      return false;
    }
    std::wstring newPipe = makeLocalPipeName();
    if (!spawnLocalTermHostBridge(hostExe, newPipe, appTheme_, "")) {
      termLog("[pipe] local bridge recovery failed: spawn serve-ui failed");
      scheduleLocalBridgeReconnect();
      return false;
    }
    pipe_.close();
    if (!pipe_.connect(newPipe, hwnd_, 2500)) {
      termLog("[pipe] local bridge recovery failed: connect timeout");
      scheduleLocalBridgeReconnect();
      return false;
    }
    pipeName_ = newPipe;
    pipeDisconnected_ = false;
    tunnelConnected_ = true;
    routeBadge_ = L"本机";
    localBridgeRetryAtMs_ = 0;
    localBridgeRetryAttempt_ = 0;
    termLog("[pipe] local bridge recovered");
    for (auto& t : tabs_) {
      if (!t->sessionId.empty() && t->status != TabStatus::Exited && t->status != TabStatus::Error) {
        t->retryAttempt = 0;
        t->retryAtMs = 0;
        t->status = TabStatus::Connecting;
        t->pendingAction = "attach";
        sendOpenTab(t.get());
      }
    }
    showToast(L"已恢复本机终端连接");
    repaint();
    return true;
  }

  void retryNow() {
    if (pipeDisconnected_) {
      if (localMode_) {
        localBridgeRetryAttempt_ = 0;
        localBridgeRetryAtMs_ = 0;
        reconnectLocalBridge();
      }
      return;
    }
    bool didAny = false;
    for (auto& t : tabs_) {
      if (t->status == TabStatus::Reconnecting && !t->sessionId.empty()) {
        t->retryAttempt = 0;
        t->retryAtMs = 0;
        t->status = TabStatus::Connecting;
        t->pendingAction = "attach";
        sendOpenTab(t.get());
        didAny = true;
      }
    }
    if (!didAny && tabs_.empty()) {
      requestSyncSessions(false);
    }
    repaint();
  }

  void requestSyncSessions(bool passive) {
    auto obj = ldq::json::Value::object();
    obj.objVal["passive"] = ldq::json::Value::boolean(passive);
    pipe_.sendJson(kMsgSyncSessions, ldq::json::stringify(obj));
  }

  void sendTabReorder() {
    auto arr = ldq::json::Value::array();
    for (const auto& t : tabs_) {
      if (!t->sessionId.empty()) {
        arr.arrVal.push_back(ldq::json::Value::string(t->sessionId));
      }
    }
    if (arr.arrVal.size() < 2) return;
    auto obj = ldq::json::Value::object();
    obj.objVal["sessionIds"] = std::move(arr);
    pipe_.sendJson(kMsgTabReorder, ldq::json::stringify(obj));
  }

  void applyRemoteSessionOrder(const std::vector<const ldq::json::Value*>& running) {
    if (tabDragging_ || running.size() < 2) return;
    std::vector<std::string> remoteOrder;
    remoteOrder.reserve(running.size());
    for (const auto* s : running) {
      std::string sid = s->getString("sessionId");
      if (!sid.empty()) remoteOrder.push_back(sid);
    }
    auto rankOf = [&](const std::string& sid) -> size_t {
      if (sid.empty()) return remoteOrder.size() + 1;
      for (size_t i = 0; i < remoteOrder.size(); ++i) {
        if (remoteOrder[i] == sid) return i;
      }
      return remoteOrder.size();
    };
    std::stable_sort(tabs_.begin(), tabs_.end(), [&](const std::unique_ptr<TabState>& a, const std::unique_ptr<TabState>& b) {
      return rankOf(a->sessionId) < rankOf(b->sessionId);
    });
  }

  bool isDarwinHost() const { return hostOs_ == "darwin"; }
  bool isLinuxHost() const { return hostOs_ == "linux"; }
  bool isUnixHost() const { return isDarwinHost() || isLinuxHost(); }
  std::wstring hostOsLabelW() const {
    return isDarwinHost() ? L"macOS" : (isLinuxHost() ? L"Linux" : L"Windows");
  }
  std::string defaultShellLabel() const {
    return shells_.empty() ? (isDarwinHost() ? "Zsh" : (isLinuxHost() ? "Bash" : "PowerShell")) : shells_[0].label;
  }
  std::string formatDefaultTitle(const std::string& label, bool elevated) const {
    if (isUnixHost()) return elevated ? ("root:" + label) : label;
    return elevated ? ("管理员:" + label) : label;
  }

  static std::string normalizeAutoTitle(const std::string& raw) {
    auto trimWs = [](const std::string& str, bool rightOnly = false) {
      size_t start = rightOnly ? 0 : str.find_first_not_of(" \t\r\n");
      if (start == std::string::npos) return std::string();
      size_t end = str.find_last_not_of(" \t\r\n");
      return str.substr(start, end - start + 1);
    };
    std::string s = trimWs(raw);
    if (s.empty()) return s;

    std::string prefix;
    std::string rest = s;
    const std::string kAdminHalf = "\xE7\xAE\xA1\xE7\x90\x86\xE5\x91\x98:";
    const std::string kAdminFull = "\xE7\xAE\xA1\xE7\x90\x86\xE5\x91\x98\xEF\xBC\x9A";
    const std::string kAdminEn = "Administrator:";
    if (rest.rfind(kAdminHalf, 0) == 0) {
      prefix = kAdminHalf;
      rest = trimWs(rest.substr(kAdminHalf.size()));
    } else if (rest.rfind(kAdminFull, 0) == 0) {
      prefix = kAdminHalf;
      rest = trimWs(rest.substr(kAdminFull.size()));
    } else if (rest.rfind(kAdminEn, 0) == 0) {
      prefix = kAdminEn;
      rest = trimWs(rest.substr(kAdminEn.size()));
    }

    std::string exePart = rest;
    std::string suffix;
    size_t dashPos = rest.find(" - ");
    if (dashPos != std::string::npos) {
      exePart = trimWs(rest.substr(0, dashPos));
      suffix = rest.substr(dashPos);
    }
    if (exePart.size() >= 2 && exePart.front() == '"' && exePart.back() == '"') {
      exePart = trimWs(exePart.substr(1, exePart.size() - 2));
    }

    auto toLowerAscii = [](std::string str) {
      for (char& ch : str) {
        if (ch >= 'A' && ch <= 'Z') ch = static_cast<char>(ch - 'A' + 'a');
      }
      return str;
    };
    bool isDrivePath = exePart.size() >= 7 &&
                       ((exePart[0] >= 'A' && exePart[0] <= 'Z') || (exePart[0] >= 'a' && exePart[0] <= 'z')) &&
                       exePart[1] == ':' && (exePart[2] == '\\' || exePart[2] == '/');
    bool isUncPath = exePart.size() >= 7 && exePart[0] == '\\' && exePart[1] == '\\';
    std::string exeLower = toLowerAscii(exePart);
    if ((!isDrivePath && !isUncPath) || exeLower.size() < 5 ||
        exeLower.compare(exeLower.size() - 4, 4, ".exe") != 0) {
      return s;
    }

    size_t sep = exePart.find_last_of("\\/");
    if (sep == std::string::npos || sep + 1 >= exePart.size()) return s;
    std::string base = exePart.substr(sep + 1);
    if (base.size() <= 4) return s;
    std::string baseLower = toLowerAscii(base);
    std::string shortName = base.substr(0, base.size() - 4);
    if (baseLower == "pwsh.exe" || baseLower == "pwsh-preview.exe") {
      shortName = "PowerShell";
    } else if (baseLower == "powershell.exe") {
      shortName = "Windows PowerShell";
    } else if (baseLower == "cmd.exe") {
      shortName = "\xE5\x91\xBD\xE4\xBB\xA4\xE6\x8F\x90\xE7\xA4\xBA\xE7\xAC\xA6";
    }
    return prefix + shortName + suffix;
  }

  void handlePipeMessage(uint8_t type, const std::vector<uint8_t>& payload) {
    switch (type) {
      case kMsgInit: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        if (v.getBool("localMode", false)) localMode_ = true;
        std::string fsid = v.getString("focusSessionId");
        if (!fsid.empty()) pendingFocusSessionId_ = fsid;
        deviceName_ = utf8ToWideStr(v.getString("deviceName", localMode_ ? "本机" : "远程设备"));
        hostOs_ = v.getString("hostOs", hostOs_);
        appTheme_ = v.getString("theme", appTheme_) == "light" ? "light" : "dark";
        tunnelConnected_ = v.getBool("connected", false);
        routeBadge_ = formatRouteBadge(v.getString("routeLabel"), v.getNumber("rttMs", 0.0), tunnelConnected_);
        hasSavedCreds_ = v.getBool("hasSavedCreds", false);
        savedUser_ = v.getString("savedUsername");
        savedDomain_ = v.getString("savedDomain");
        defaultUser_ = v.getString("defaultUsername");
        applyThemeAndScheme();
        updateWindowTitle();
        requestSyncSessions(initSyncDone_);
        break;
      }
      case kMsgRouteStatus: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        tunnelConnected_ = v.getBool("connected", false);
        routeBadge_ = formatRouteBadge(v.getString("routeLabel"), v.getNumber("rttMs", 0.0), tunnelConnected_);
        if (v.get("theme") != nullptr) {
          std::string th = v.getString("theme", appTheme_) == "light" ? "light" : "dark";
          if (th != appTheme_) {
            appTheme_ = th;
            applyThemeAndScheme();
          }
        }
        repaint();
        break;
      }
      case kMsgNetworkStatus: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        netState_.connected = v.getBool("connected", false);
        netState_.transportMode = v.getString("transportMode", "P2P_FIRST");
        netState_.autoSwitchRelay = v.getBool("autoSwitchRelay", true);
        netState_.hasTunnelToken = v.getBool("hasTunnelToken", false);
        netState_.tunnelServer = v.getString("tunnelServer");
        netState_.modeLabel = v.getString("modeLabel", "未连接");
        netState_.activeRoute = v.getString("activeRoute");
        netState_.activeAddr = v.getString("activeAddr");
        netState_.rttMs = v.getNumber("rttMs", -1.0);
        netState_.minRttMs = v.getNumber("minRttMs", -1.0);
        netState_.jitterMs = v.getNumber("jitterMs", 0.0);
        netState_.lossPct = v.getNumber("lossPct", 0.0);
        netState_.rxBytesPerSec = static_cast<uint64_t>(std::max(0.0, v.getNumber("rxBytesPerSec", 0.0)));
        netState_.txBytesPerSec = static_cast<uint64_t>(std::max(0.0, v.getNumber("txBytesPerSec", 0.0)));
        netState_.totalRxBytes = static_cast<uint64_t>(std::max(0.0, v.getNumber("totalRxBytes", 0.0)));
        netState_.totalTxBytes = static_cast<uint64_t>(std::max(0.0, v.getNumber("totalTxBytes", 0.0)));
        netState_.startedAtMs = static_cast<int64_t>(v.getNumber("startedAtMs", 0.0));
        netState_.relayDisabled = v.getBool("relayDisabled", false);
        netState_.notice = v.getString("notice");
        netState_.error = v.getString("error");
        netState_.relayPoolIds.clear();
        if (auto* arr = v.get("relayPoolIds"); arr && arr->isArray()) {
          for (const auto& item : arr->arrVal) {
            if (item.isString() && !item.strVal.empty()) netState_.relayPoolIds.push_back(item.strVal);
          }
        }
        netState_.relayPool.clear();
        if (auto* arr = v.get("relayPool"); arr && arr->isArray()) {
          for (const auto& item : arr->arrVal) {
            netState_.relayPool.push_back({item.getString("id"), item.getString("name"), item.getString("addr")});
          }
        }
        netState_.routes.clear();
        if (auto* arr = v.get("routes"); arr && arr->isArray()) {
          for (const auto& item : arr->arrVal) {
            TermNetRoute rt;
            rt.kind = item.getString("kind");
            rt.label = item.getString("label");
            rt.nodeName = item.getString("nodeName");
            rt.addr = item.getString("addr");
            rt.reachable = item.getBool("reachable", false);
            rt.relayDisabled = item.getBool("relayDisabled", false);
            rt.rttMs = item.getNumber("rttMs", 0.0);
            rt.lossPct = item.getNumber("lossPct", 0.0);
            rt.current = item.getBool("current", false);
            netState_.routes.push_back(std::move(rt));
          }
        }
        if (!netDraftDirty_) {
          netDraftMode_ = netState_.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
          netDraftPoolIds_ = netState_.relayPoolIds;
        }
        repaint();
        break;
      }
      case kMsgSessions: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        bool passive = v.getBool("passive", false);
        bool ok = v.getBool("ok", false);
        if (!ok) {
          if (!passive && tabs_.empty()) {
            emptyTitle_ = localMode_ ? L"无法打开本机终端" : L"无法打开远程终端";
            emptyDesc_ = utf8ToWideStr(v.getString("error", localMode_ ? "连接本机终端失败" : "连接远程终端失败"));
            emptyShowRetry_ = true;
            showEmptyCard_ = true;
            repaint();
          } else if (!passive && v.getString("errorCode") != "tunnel_disconnected") {
            showToast(utf8ToWideStr(v.getString("error", "同步终端会话失败")));
          }
          break;
        }
        std::string nextHostOs = v.getString("hostOs");
        if (!nextHostOs.empty()) hostOs_ = nextHostOs;
        if (auto* shArr = v.get("shells"); shArr && shArr->isArray() && !shArr->arrVal.empty()) {
          shells_.clear();
          for (const auto& s : shArr->arrVal) {
            shells_.push_back({s.getString("id"), s.getString("label")});
          }
        }
        if (!passive) {
          tunnelConnected_ = v.getBool("connected", tunnelConnected_);
          routeBadge_ = formatRouteBadge(v.getString("routeLabel"), v.getNumber("rttMs", 0.0), tunnelConnected_);
        }
        std::set<std::string> runningIds;
        std::vector<const ldq::json::Value*> running;
        if (auto* arr = v.get("sessions"); arr && arr->isArray()) {
          for (const auto& s : arr->arrVal) {
            if (s.getString("state") == "running") {
              std::string sid = s.getString("sessionId");
              if (!sid.empty()) {
                runningIds.insert(sid);
                running.push_back(&s);
              }
            }
          }
        }
        for (auto it = recentlyKilled_.begin(); it != recentlyKilled_.end();) {
          if (!runningIds.count(*it)) it = recentlyKilled_.erase(it);
          else ++it;
        }

        if (!initSyncDone_) {
          initSyncDone_ = true;
          if (!running.empty()) {
            for (const auto* s : running) {
              createTab("attach", s->getString("sessionId"), s->getString("shell"),
                        s->getBool("elevated", true), s->getString("title"),
                        s->getBool("customTitle", false), true, TabStatus::Connecting);
            }
            applyPendingFocusSession();
          } else {
            pendingFocusSessionId_.clear();
            std::string defShell = shells_.empty() ? "" : shells_[0].id;
            std::string defLabel = defaultShellLabel();
            bool defElev = defaultNewTabElevated();
            createTab("create", "", defShell, defElev, formatDefaultTitle(defLabel, defElev), false, true, TabStatus::Connecting);
          }
        } else {
          int added = 0;
          for (const auto* s : running) {
            std::string sid = s->getString("sessionId");
            if (recentlyKilled_.count(sid)) continue;
            TabState* existing = nullptr;
            for (auto& t : tabs_) {
              if (t->sessionId == sid) { existing = t.get(); break; }
            }
            std::string rawTitle = s->getString("title");
            bool nextCustom = s->getBool("customTitle", false);
            std::string nextTitle = nextCustom ? rawTitle : normalizeAutoTitle(rawTitle);
            if (existing) {
              if (editingTabId_ != existing->localId && !nextTitle.empty()) {
                if (existing->title != nextTitle || existing->hasCustomTitle != nextCustom) {
                  existing->title = nextTitle;
                  existing->hasCustomTitle = nextCustom;
                  if (nextCustom) existing->customTitle = nextTitle;
                  else { existing->customTitle.clear(); existing->autoTitle = nextTitle; }
                  if (existing->localId == activeTabId_) updateWindowTitle();
                }
              }
            } else {
              createTab("attach", sid, s->getString("shell"), s->getBool("elevated", true),
                        nextTitle, nextCustom, false, TabStatus::Detached);
              added++;
            }
          }
          for (size_t i = tabs_.size(); i-- > 0;) {
            if (tabs_[i]->status == TabStatus::Detached && !runningIds.count(tabs_[i]->sessionId)) {
              removeTabLocal(tabs_[i]->localId, false);
            }
          }
          applyRemoteSessionOrder(running);
          applyPendingFocusSession();
          if (!passive) {
            if (added > 0) showToast(L"已同步 " + std::to_wstring(added) + L" 个后台终端会话（绿点标签点击接管）");
            else showToast(L"当前没有其他后台运行中的终端会话");
          }
        }
        repaint();
        break;
      }
      case kMsgTabOpened: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        uint32_t lid = static_cast<uint32_t>(v.getInt("localId"));
        auto* t = getTab(lid);
        if (!t) break;
        std::string nextHostOs = v.getString("hostOs");
        if (!nextHostOs.empty()) hostOs_ = nextHostOs;
        if (auto* shArr = v.get("availableShells"); shArr && shArr->isArray() && !shArr->arrVal.empty()) {
          shells_.clear();
          for (const auto& s : shArr->arrVal) shells_.push_back({s.getString("id"), s.getString("label")});
        }
        uint64_t currentSeq = static_cast<uint64_t>(std::max<int64_t>(0, v.getInt("currentSeq")));
        uint64_t sessSeq = 0;
        if (auto* sess = v.get("session"); sess && sess->isObject()) {
          sessSeq = static_cast<uint64_t>(std::max<int64_t>(0, sess->getInt("seq")));
          std::string sid = sess->getString("sessionId");
          if (!sid.empty()) t->sessionId = sid;
          t->shell = sess->getString("shell", t->shell);
          t->elevated = sess->getBool("elevated", t->elevated);
          std::string rawTitle = sess->getString("title");
          bool custom = sess->getBool("customTitle", false);
          std::string ttl = custom ? rawTitle : normalizeAutoTitle(rawTitle);
          if (!ttl.empty()) {
            t->title = ttl;
            t->hasCustomTitle = custom;
            if (custom) t->customTitle = ttl;
            else { t->customTitle.clear(); t->autoTitle = ttl; }
          }
        }
        uint64_t baseSeq = static_cast<uint64_t>(std::max<int64_t>(0, v.getInt("replayBaseSeq")));
        if (baseSeq > t->lastSeq) t->lastSeq = baseSeq;
        t->replayEndSeq = std::max({t->replayEndSeq, currentSeq, sessSeq, baseSeq});
        t->status = TabStatus::Connected;
        t->lastError.clear();
        t->connectedAtMs = nowMs();
        t->retryAtMs = 0;
        tunnelConnected_ = v.getBool("connected", tunnelConnected_);
        routeBadge_ = formatRouteBadge(v.getString("routeLabel"), v.getNumber("rttMs", 0.0), tunnelConnected_);
        if (t->localId == activeTabId_) updateWindowTitle();
        repaint();
        break;
      }
      case kMsgTabData: {
        if (payload.size() <= 12) break;
        uint32_t lid = 0;
        uint64_t seq = 0;
        std::memcpy(&lid, payload.data(), 4);
        std::memcpy(&seq, payload.data() + 4, 8);
        auto* t = getTab(lid);
        if (!t || !t->buf) break;
        if (seq > t->lastSeq) t->lastSeq = seq;
        bool isReplay = (t->replayEndSeq > 0 && seq <= t->replayEndSeq);
        t->buf->setNotificationsSuppressed(isReplay);
        t->buf->writeBytes(payload.data() + 12, payload.size() - 12);
        t->buf->setNotificationsSuppressed(false);
        if (lid == activeTabId_) {
          updateImePosition();
          repaint();
        }
        break;
      }
      case kMsgTabTitle: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        auto* t = getTab(static_cast<uint32_t>(v.getInt("localId")));
        if (!t || editingTabId_ == t->localId) break;
        std::string ttl = v.getString("title");
        if (!ttl.empty()) {
          bool isCustom = v.get("customTitle") ? v.getBool("customTitle") : t->hasCustomTitle;
          std::string resolved = isCustom ? ttl : normalizeAutoTitle(ttl);
          t->title = resolved;
          if (v.get("customTitle")) {
            t->hasCustomTitle = isCustom;
            if (isCustom) t->customTitle = resolved;
            else { t->customTitle.clear(); t->autoTitle = resolved; }
          } else if (!t->hasCustomTitle) {
            t->autoTitle = resolved;
          }
          if (t->localId == activeTabId_) updateWindowTitle();
          repaint();
        }
        break;
      }
      case kMsgTabExit: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        uint32_t lid = static_cast<uint32_t>(v.getInt("localId"));
        int code = static_cast<int>(v.getInt("exitCode"));
        auto* t = getTab(lid);
        if (!t) break;
        t->status = TabStatus::Exited;
        if (code == 0 && !t->killedByUser) {
          removeTabLocal(lid, true);
        } else {
          std::string msg = "\r\n\x1b[90m[进程已退出，退出代码 " + std::to_string(code) + "]\x1b[0m\r\n";
          t->buf->appendLocalText(msg.c_str());
          repaint();
        }
        break;
      }
      case kMsgTabClosed: {
        ldq::json::Value v;
        ldq::json::parse(std::string(payload.begin(), payload.end()), v);
        uint32_t lid = static_cast<uint32_t>(v.getInt("localId"));
        auto* t = getTab(lid);
        if (!t) break;
        std::string err = v.getString("error");
        termLog("[tab] closed localId=" + std::to_string(lid) + " err=" + err);
        scheduleTabReconnect(t, err);
        break;
      }
      case kMsgTabError: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        uint32_t lid = static_cast<uint32_t>(v.getInt("localId"));
        auto* t = getTab(lid);
        if (!t) break;
        std::string errCode = v.getString("errorCode");
        std::string errText = v.getString("error", "打开终端失败");
        std::string action = v.getString("action", t->pendingAction);
        termLog("[tab] error localId=" + std::to_string(lid) + " action=" + action + " code=" + errCode + " err=" + errText);
        if (errCode == "auth_required" || errCode == "auth_failed") {
          std::string defUser = v.getString("defaultUser", savedUser_.empty() ? defaultUser_ : savedUser_);
          PendingCredAction pa{true, t->shell, t->elevated, t->pendingForceLogon};
          if (t->sessionId.empty()) removeTabLocal(lid, false);
          openCredDialog(errCode == "auth_failed"
                             ? (hostOsLabelW() + L" 登录验证失败")
                             : (L"需要 " + hostOsLabelW() + L" 登录凭证"),
                         defUser, pa);
          break;
        }
        if (errCode == "not_found" && action == "attach") {
          t->status = TabStatus::Exited;
          t->buf->appendLocalText("\r\n\x1b[33m[该终端会话已在远程主机结束]\x1b[0m\r\n");
          repaint();
          break;
        }
        if (action == "attach" && errCode != "terminal_denied" && errCode != "unsupported_os" && !t->sessionId.empty()) {
          scheduleTabReconnect(t, errText);
          break;
        }
        t->status = TabStatus::Error;
        t->lastError = errText;
        std::string line = "\r\n\x1b[31m[错误] " + errText + "\x1b[0m\r\n";
        t->buf->appendLocalText(line.c_str());
        showToast(utf8ToWideStr(errText));
        repaint();
        break;
      }
      case kMsgFocus: {
        std::string sid;
        if (!payload.empty()) {
          ldq::json::Value v;
          if (ldq::json::parse(std::string(payload.begin(), payload.end()), v)) {
            sid = v.getString("sessionId");
          }
        }
        focusOrQueueSession(sid);
        break;
      }
      case kMsgClose:
        PostMessageW(hwnd_, WM_CLOSE, 0, 0);
        break;
      case kMsgCredsResult: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        if (v.getBool("ok", false)) {
          hasSavedCreds_ = v.getBool("hasSavedCreds", false);
          savedUser_ = v.getString("savedUsername");
          savedDomain_ = v.getString("savedDomain");
          showToast(hasSavedCreds_ ? L"已加密保存终端登录凭证" : L"已清除保存的终端凭证");
          repaint();
        } else {
          showToast(utf8ToWideStr(v.getString("error", "保存凭证失败")));
        }
        break;
      }
      case kMsgStagePasteResult: {
        ldq::json::Value v;
        if (!ldq::json::parse(std::string(payload.begin(), payload.end()), v)) break;
        uint32_t lid = static_cast<uint32_t>(v.getInt("localId"));
        if (v.getBool("ok", false)) {
          std::string pasteText = v.getString("pasteText");
          if (auto* t = getTab(lid); t && t->buf && t->status == TabStatus::Connected && !pasteText.empty()) {
            t->buf->clearGhostSuggestion();
            resetCursorBlink();
            t->buf->scrollToBottom();
            t->buf->sendPaste(pasteText);
            if (!localMode_) {
              int cnt = static_cast<int>(v.getInt("count", 1));
              showToast(cnt > 1 ? (L"已上传并粘贴 " + std::to_wstring(cnt) + L" 个文件路径")
                                : L"已上传并粘贴路径");
            } else {
              toastText_.clear();
            }
            repaint();
          }
        } else {
          showToast(utf8ToWideStr(v.getString("error", "粘贴图片/文件失败")));
        }
        break;
      }
      default:
        break;
    }
  }

  void triggerStagePasteFiles(TabState* t, const std::vector<std::string>& paths,
                              const std::string& kind, bool deleteAfterSend) {
    if (!t || t->status != TabStatus::Connected || paths.empty()) {
      if (deleteAfterSend) {
        for (const auto& p : paths) DeleteFileW(utf8ToWideStr(p).c_str());
      }
      return;
    }
    constexpr uint64_t kMaxPasteBytes = 20ull * 1024ull * 1024ull;
    uint64_t totalBytes = 0;
    std::vector<std::string> valid;
    for (const auto& p : paths) {
      std::wstring wp = utf8ToWideStr(p);
      WIN32_FILE_ATTRIBUTE_DATA fad{};
      if (!GetFileAttributesExW(wp.c_str(), GetFileExInfoStandard, &fad)) continue;
      bool isDir = (fad.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY) != 0;
      if (isDir) {
        if (localMode_) valid.push_back(p);
        continue;
      }
      uint64_t sz = (static_cast<uint64_t>(fad.nFileSizeHigh) << 32) | fad.nFileSizeLow;
      if (!localMode_ && (sz == 0 || sz > kMaxPasteBytes)) {
        if (deleteAfterSend) DeleteFileW(wp.c_str());
        showToast(sz == 0 ? L"粘贴文件为空" : L"单个文件超过 20 MB 上限");
        return;
      }
      totalBytes += sz;
      valid.push_back(p);
      if (valid.size() >= 16) break;
    }
    if (valid.empty()) {
      if (deleteAfterSend) {
        for (const auto& p : paths) DeleteFileW(utf8ToWideStr(p).c_str());
      }
      showToast(L"仅支持拖入/粘贴本地文件");
      return;
    }
    ldq::json::Value req = ldq::json::Value::object();
    req.objVal["reqId"] = ldq::json::Value::number(++nextStagePasteReqId_);
    req.objVal["localId"] = ldq::json::Value::number(t->localId);
    req.objVal["kind"] = ldq::json::Value::string(kind);
    req.objVal["deleteAfterSend"] = ldq::json::Value::boolean(deleteAfterSend);
    ldq::json::Value arr = ldq::json::Value::array();
    for (const auto& p : valid) arr.arrVal.push_back(ldq::json::Value::string(p));
    req.objVal["paths"] = std::move(arr);
    if (!localMode_) {
      std::wstring label = (kind == "image") ? L"图片" : L"文件";
      if (valid.size() > 1) {
        showToast(L"正在上传 " + std::to_wstring(valid.size()) + L" 个" + label + L" (" + formatByteSizeW(totalBytes) + L")...");
      } else {
        showToast(L"正在上传" + label + L" (" + formatByteSizeW(totalBytes) + L")...");
      }
    }
    pipe_.sendJson(kMsgStagePaste, ldq::json::stringify(req));
  }

  static bool hasPasteLineBreak(const std::string& s) {
    return s.find('\n') != std::string::npos || s.find('\r') != std::string::npos;
  }

  static std::string collapseMultilineToSingleLine(const std::string& raw) {
    std::string norm;
    norm.reserve(raw.size());
    for (size_t i = 0; i < raw.size(); ++i) {
      if (raw[i] == '\r') {
        norm.push_back('\n');
        if (i + 1 < raw.size() && raw[i + 1] == '\n') ++i;
      } else {
        norm.push_back(raw[i]);
      }
    }
    while (!norm.empty() && norm.back() == '\n') norm.pop_back();
    std::string out;
    out.reserve(norm.size());
    size_t pos = 0;
    while (pos < norm.size()) {
      size_t nl = norm.find('\n', pos);
      std::string seg = (nl == std::string::npos) ? norm.substr(pos) : norm.substr(pos, nl - pos);
      bool hasMore = (nl != std::string::npos);
      if (!out.empty()) {
        size_t lead = 0;
        while (lead < seg.size() && (seg[lead] == ' ' || seg[lead] == '\t')) ++lead;
        seg.erase(0, lead);
      }
      if (hasMore && !seg.empty() && seg.back() == '\\') {
        seg.pop_back();
        while (!seg.empty() && (seg.back() == ' ' || seg.back() == '\t')) seg.pop_back();
      }
      if (!seg.empty()) {
        if (!out.empty() && out.back() != ' ' && out.back() != '\t') {
          out.push_back(' ');
        }
        out += seg;
      }
      if (!hasMore) break;
      pos = nl + 1;
    }
    return out;
  }

  void closePasteConfirmModal() {
    if (!pasteModal_.open) return;
    pasteModal_ = {};
    if (hoveredKind_ == HitKind::PasteModalBackdrop || hoveredKind_ == HitKind::PasteModalSurface ||
        hoveredKind_ == HitKind::PasteModalCancel || hoveredKind_ == HitKind::PasteModalRaw ||
        hoveredKind_ == HitKind::PasteModalSingleLine) {
      hoveredKind_ = HitKind::None;
      hoveredData_.clear();
    }
  }

  void openPasteConfirmModal(TabState* t, std::string rawText) {
    if (!t || !t->buf || rawText.empty()) return;
    if (panelOpen_) closePanel();
    updateHoverUrl(-1, 0, 0);

    PendingPasteModal m{};
    m.open = true;
    m.tabId = t->localId;
    m.rawText = std::move(rawText);

    // Count line breaks, UTF-8 codepoints, and split into display preview lines (up to 4 lines).
    const std::string& src = m.rawText;
    int breaks = 0;
    int totalChars = 0;
    for (size_t i = 0; i < src.size(); ++i) {
      unsigned char b = static_cast<unsigned char>(src[i]);
      if ((b & 0xC0u) != 0x80u) ++totalChars;
      if (src[i] == '\r') {
        ++breaks;
        if (i + 1 < src.size() && src[i + 1] == '\n') ++i;
      } else if (src[i] == '\n') {
        ++breaks;
      }
    }
    m.breaks = breaks;
    m.charCount = totalChars;

    int totalLines = 0;
    size_t pos = 0;
    while (pos <= src.size()) {
      size_t end = pos;
      while (end < src.size() && src[end] != '\r' && src[end] != '\n') ++end;
      ++totalLines;
      if (m.previewLines.size() < 4) {
        std::string seg = src.substr(pos, end - pos);
        // Expand tabs for tidy monospace alignment and cap excessively long preview lines.
        std::string clean;
        clean.reserve(std::min<size_t>(seg.size(), 256));
        for (size_t k = 0; k < seg.size() && clean.size() < 240; ++k) {
          unsigned char ch = static_cast<unsigned char>(seg[k]);
          if (ch == '\t') {
            clean += "    ";
          } else if (ch >= 0x20u || ch >= 0x80u) {
            clean.push_back(static_cast<char>(ch));
          }
        }
        std::wstring wline = utf8ToWideStr(clean);
        if (wline.size() > 140) {
          wline.resize(140);
          wline += L"…";
        }
        m.previewLines.push_back(std::move(wline));
      }
      if (end >= src.size()) break;
      if (src[end] == '\r' && end + 1 < src.size() && src[end + 1] == '\n') {
        pos = end + 2;
      } else {
        pos = end + 1;
      }
      if (pos == src.size()) {
        // Trailing newline creates an empty final line only if user pasted trailing newline;
        // do not inflate visual preview with an extra empty row beyond the actual line break.
        break;
      }
    }
    m.lineCount = std::max(1, totalLines);
    m.hiddenLines = std::max(0, m.lineCount - static_cast<int>(m.previewLines.size()));

    pasteModal_ = std::move(m);
    repaint();
  }

  void resolvePasteConfirmModal(int action) {
    if (!pasteModal_.open) return;
    uint32_t tabId = pasteModal_.tabId;
    std::string raw = std::move(pasteModal_.rawText);
    closePasteConfirmModal();
    if (action == 1 || action == 2) {
      std::string toSend = (action == 1) ? collapseMultilineToSingleLine(raw) : raw;
      if (!toSend.empty()) {
        if (auto* t = getTab(tabId); t && t->buf && t->status == TabStatus::Connected) {
          t->buf->clearGhostSuggestion();
          resetCursorBlink();
          t->buf->scrollToBottom();
          t->buf->sendPaste(toSend);
        }
      }
    }
    repaint();
  }

  bool handlePasteIntoTab(TabState* t, bool allowRawCtrlVFallback) {
    if (!t || !t->buf || t->status != TabStatus::Connected) return false;
    std::string clip = getClipboardUtf8(hwnd_);
    if (!clip.empty()) {
      if (!t->buf->bracketedPaste() && hasPasteLineBreak(clip)) {
        openPasteConfirmModal(t, std::move(clip));
        return true;
      }
      t->buf->clearGhostSuggestion();
      resetCursorBlink();
      t->buf->scrollToBottom();
      t->buf->sendPaste(clip);
      return true;
    }
    auto files = getClipboardDroppedFiles(hwnd_, localMode_);
    if (!files.empty()) {
      triggerStagePasteFiles(t, files, areAllImagePaths(files) ? "image" : "file", false);
      return true;
    }
    std::string tmpPng;
    uint64_t imgBytes = 0;
    if (extractClipboardImageToTempPng(hwnd_, tmpPng, imgBytes)) {
      triggerStagePasteFiles(t, {tmpPng}, "image", true);
      return true;
    }
    return !allowRawCtrlVFallback;
  }

  std::wstring formatRouteBadge(const std::string& label, double rttMs, bool connected) {
    if (!connected) return {};
    std::wstring out = utf8ToWideStr(label.empty() ? "已连接" : label);
    if (rttMs > 0.5) out += L" · " + std::to_wstring(static_cast<int>(std::lround(rttMs))) + L"ms";
    return out;
  }

  void applyThemeAndScheme() {
    scheme_ = resolveColorScheme(prefs_.colorSchemeId, prefs_.themeOverride, appTheme_);
    const int cbMode = contrastBoostModeFromString(prefs_.contrastBoost);
    for (auto& t : tabs_) {
      if (t->buf) {
        t->buf->applyColorScheme(scheme_);
        t->buf->setContrastBoostMode(cbMode);
      }
    }
    updateFontSearchBrush();
    updateRenameBrush();
    if (fontSearchHwnd_) InvalidateRect(fontSearchHwnd_, nullptr, TRUE);
    if (editHwnd_) InvalidateRect(editHwnd_, nullptr, TRUE);
    applyDwmTheme();
    repaint();
  }

  void updateRenameBrush() {
    if (editBgBrush_) {
      DeleteObject(editBgBrush_);
      editBgBrush_ = nullptr;
    }
    editBgBrush_ = CreateSolidBrush(rgbToColorRef(scheme_.stripBg));
  }

  void updateFontSearchBrush() {
    if (fontSearchBgBrush_) {
      DeleteObject(fontSearchBgBrush_);
      fontSearchBgBrush_ = nullptr;
    }
    uint32_t cBg = 0, cFg = 0, cMuted = 0;
    TermRenderer::getPanelSearchColors(appTheme_ == "light", cBg, cFg, cMuted);
    fontSearchBgBrush_ = CreateSolidBrush(rgbToColorRef(cBg));
  }

  void rebuildFontSearchFont() {
    float s = renderer_.dpiScale();
    if (fontSearchFont_) {
      DeleteObject(fontSearchFont_);
      fontSearchFont_ = nullptr;
    }
    fontSearchFontScale_ = s;
    fontSearchFont_ = CreateFontW(-static_cast<int>(std::lround(13.0f * s)), 0, 0, 0, FW_NORMAL,
                                  FALSE, FALSE, FALSE, DEFAULT_CHARSET, 0, 0, CLEARTYPE_QUALITY, 0,
                                  L"Microsoft YaHei UI");
    fontSearchTextHeightPx_ = static_cast<int>(std::lround(17.0f * s));
    if (fontSearchHwnd_ && fontSearchFont_) {
      SendMessageW(fontSearchHwnd_, WM_SETFONT, reinterpret_cast<WPARAM>(fontSearchFont_), TRUE);
      HDC hdc = GetDC(fontSearchHwnd_);
      if (hdc) {
        HFONT oldF = static_cast<HFONT>(SelectObject(hdc, fontSearchFont_));
        TEXTMETRICW tm{};
        if (GetTextMetricsW(hdc, &tm) && tm.tmHeight > 4) {
          fontSearchTextHeightPx_ = tm.tmHeight;
        }
        SelectObject(hdc, oldF);
        ReleaseDC(fontSearchHwnd_, hdc);
      }
    }
  }

  void positionFontSearchEdit(bool force = false) {
    if (!fontSearchHwnd_) return;
    float s = renderer_.dpiScale();
    if (std::fabs(s - fontSearchFontScale_) > 0.02f) {
      rebuildFontSearchFont();
    }
    D2D1_RECT_F rBox = renderer_.calcFontSearchRect(
        prefs_, orbDragging_ ? orbDragCurX_ : -1.0f, orbDragging_ ? orbDragCurY_ : -1.0f);
    float rightPad = fontSearchQuery_.empty() ? 8.0f : 28.0f;
    int left = static_cast<int>(std::lround((rBox.left + 29.0f) * s));
    int right = static_cast<int>(std::lround((rBox.right - rightPad) * s));
    int boxTop = static_cast<int>(std::lround(rBox.top * s));
    int boxBot = static_cast<int>(std::lround(rBox.bottom * s));
    int boxH = std::max(12, boxBot - boxTop);
    int eh = std::clamp(fontSearchTextHeightPx_ + 2, 12, std::max(12, boxH - 4));
    int top = boxTop + (boxH - eh) / 2;
    RECT next{left, top, std::max(left + 20, right), top + eh};
    if (force || !EqualRect(&next, &lastFontSearchRect_)) {
      lastFontSearchRect_ = next;
      SetWindowPos(fontSearchHwnd_, nullptr, next.left, next.top,
                   next.right - next.left, next.bottom - next.top,
                   SWP_NOZORDER | SWP_NOACTIVATE);
    }
  }

  void openFontSearchEdit() {
    if (fontSearchHwnd_) {
      fontSearchQuery_.clear();
      SetWindowTextW(fontSearchHwnd_, L"");
      positionFontSearchEdit(true);
      SetFocus(fontSearchHwnd_);
      return;
    }
    fontSearchQuery_.clear();
    updateFontSearchBrush();
    fontSearchHwnd_ = CreateWindowExW(
        0, L"EDIT", L"",
        WS_CHILD | WS_VISIBLE | ES_AUTOHSCROLL,
        0, 0, 10, 10,
        hwnd_, reinterpret_cast<HMENU>(static_cast<INT_PTR>(kIdFontSearchEdit)), hInst_, nullptr);
    if (!fontSearchHwnd_) return;
    SetWindowLongPtrW(fontSearchHwnd_, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(this));
    origFontSearchProc_ = reinterpret_cast<WNDPROC>(
        SetWindowLongPtrW(fontSearchHwnd_, GWLP_WNDPROC, reinterpret_cast<LONG_PTR>(&TermApp::fontSearchEditProc)));
    rebuildFontSearchFont();
    positionFontSearchEdit(true);
    SetFocus(fontSearchHwnd_);
  }

  void destroyFontSearchEdit() {
    if (fontSearchHwnd_) {
      HWND ed = fontSearchHwnd_;
      fontSearchHwnd_ = nullptr;
      origFontSearchProc_ = nullptr;
      DestroyWindow(ed);
    }
    if (fontSearchFont_) {
      DeleteObject(fontSearchFont_);
      fontSearchFont_ = nullptr;
    }
    if (fontSearchBgBrush_) {
      DeleteObject(fontSearchBgBrush_);
      fontSearchBgBrush_ = nullptr;
    }
    fontSearchFontScale_ = 0.0f;
    fontSearchFocused_ = false;
    fontSearchQuery_.clear();
    SetRectEmpty(&lastFontSearchRect_);
  }

  void cancelTermTileReorder(bool restoreOrder) {
    if (hwnd_) KillTimer(hwnd_, kTimerTermTileHold);
    if (termTileDragging_ && restoreOrder && !termTileStartOrder_.empty()) {
      termTileOrder_ = termTileStartOrder_;
    }
    termTileDragging_ = false;
    termTilePressedKey_.clear();
    termTileStartOrder_.clear();
    termTileOffsetX_ = 0.0f;
  }

  static std::string termTileKeyForHit(HitKind hk) {
    switch (hk) {
      case HitKind::TileExit: return "exit";
      case HitKind::TileNewTab: return "new_tab";
      case HitKind::TileSync: return "sync";
      default: return {};
    }
  }

  void ensureTermTileOrderLoaded() {
    if (termTileOrderLoaded_) return;
    termTileOrderLoaded_ = true;
    const auto path = termTileOrderPathFromPrefsPath(getPrefsPath());
    termTileOrder_ = mergeTermTileOrder(parseTermTileOrder(loadTermTileOrderRaw(path)));
  }

  void closePanel() {
    cancelTermTileReorder(true);
    bool hadFocus = (fontSearchHwnd_ && GetFocus() == fontSearchHwnd_);
    panelOpen_ = false;
    panelScrollY_ = 0.0f;
    panelScrollDragging_ = false;
    destroyFontSearchEdit();
    if (hadFocus && hwnd_) SetFocus(hwnd_);
  }

  void setPanelPage(PanelPage page) {
    cancelTermTileReorder(true);
    panelPage_ = page;
    panelScrollY_ = 0.0f;
    panelScrollDragging_ = false;
    if (page == PanelPage::FontLatin || page == PanelPage::FontCjk) {
      openFontSearchEdit();
    } else {
      bool hadFocus = (fontSearchHwnd_ && GetFocus() == fontSearchHwnd_);
      destroyFontSearchEdit();
      if (hadFocus && hwnd_) SetFocus(hwnd_);
    }
  }

  void setFontSize(float sizePt) {
    float next = clampSnapFontSizePt(sizePt);
    if (std::fabs(next - prefs_.fontSizePt) < 0.001f) return;
    prefs_.fontSizePt = next;
    savePrefs(prefs_);
    renderer_.updateFontSize(next);
    syncAllTabSizes();
    showToast(L"字体大小：" + formatFontSizePtWide(next));
    repaint();
  }

  void setLineHeight(float lh) {
    float snapped = clampSnapLineHeight(lh);
    if (std::fabs(snapped - prefs_.lineHeight) < 0.001f) return;
    prefs_.lineHeight = snapped;
    savePrefs(prefs_);
    renderer_.updateLineHeight(snapped);
    syncAllTabSizes(false);
    showToast(snapped <= 0.0f ? L"行高：自动" : (L"行高：" + formatLineHeightWide(snapped)));
    repaint();
  }

  void setCellWidth(float cw) {
    float snapped = clampSnapCellWidth(cw);
    if (std::fabs(snapped - prefs_.cellWidth) < 0.001f) return;
    prefs_.cellWidth = snapped;
    savePrefs(prefs_);
    renderer_.updateCellWidth(snapped);
    syncAllTabSizes(false);
    showToast(snapped <= 0.0f ? L"单元格宽度：自动" : (L"单元格宽度：" + formatCellWidthWide(snapped)));
    repaint();
  }

  void syncAllTabSizes(bool forceSendPipe = false) {
    if (IsIconic(hwnd_) || renderer_.viewWidthDip() < 60.0f || renderer_.viewHeightDip() < 60.0f) {
      return;
    }
    int cols = 80, rows = 24;
    renderer_.calcGridSize(cols, rows);
    for (auto& t : tabs_) {
      if (t->buf && (t->buf->cols() != cols || t->buf->rows() != rows)) {
        t->buf->resize(cols, rows);
      }
      if (t->status == TabStatus::Connected &&
          (forceSendPipe || t->lastSentCols != cols || t->lastSentRows != rows)) {
        t->lastSentCols = cols;
        t->lastSentRows = rows;
        pipe_.sendTabResize(t->localId, static_cast<uint16_t>(cols), static_cast<uint16_t>(rows));
      }
    }
    updateImePosition();
  }

  void updateImePosition() {
    auto* act = getActiveTab();
    if (!act || !act->buf || !hwnd_) return;
    HIMC himc = ImmGetContext(hwnd_);
    if (!himc) return;
    VTermPos cp = act->buf->cursorPos();
    D2D1_POINT_2F dip = renderer_.cellToDip(cp.row, cp.col);
    float s = renderer_.dpiScale();
    LONG px = static_cast<LONG>(std::lround(dip.x * s));
    LONG py = static_cast<LONG>(std::lround(dip.y * s));
    LONG ph = static_cast<LONG>(std::lround(renderer_.cellHeightDip() * s));
    COMPOSITIONFORM cf{};
    cf.dwStyle = CFS_POINT;
    cf.ptCurrentPos = {px, py};
    ImmSetCompositionWindow(himc, &cf);
    CANDIDATEFORM cand{};
    cand.dwIndex = 0;
    cand.dwStyle = CFS_EXCLUDE;
    cand.ptCurrentPos = {px, py + ph};
    cand.rcArea = {px, py, px + static_cast<LONG>(std::lround(renderer_.cellWidthDip() * s)), py + ph};
    ImmSetCandidateWindow(himc, &cand);
    ImmReleaseContext(hwnd_, himc);
  }

  void showShellMenu(float dipX, float dipY) {
    HMENU hMenu = CreatePopupMenu();
    if (!hMenu) return;
    std::vector<ShellOption> list = shells_;
    if (list.empty()) {
      if (isDarwinHost()) {
        list = {{"zsh", "Zsh"}, {"bash", "Bash"}, {"sh", "sh"}};
      } else if (isLinuxHost()) {
        list = {{"bash", "Bash"}, {"sh", "sh"}, {"zsh", "Zsh"}};
      } else {
        list = {{"pwsh", "PowerShell 7"}, {"powershell", "PowerShell"}, {"cmd", "命令提示符"}};
      }
    }
    if (localMode_) {
      AppendMenuW(hMenu, MF_STRING | MF_GRAYED, 0,
                  localElevated_ ? L"新建本机管理员终端" : L"新建本机终端");
      for (size_t i = 0; i < list.size() && i < 20; ++i) {
        std::wstring lbl = utf8ToWideStr(list[i].label) + (i == 0 ? L"\t默认" : (localElevated_ ? L"\t管理员" : L""));
        UINT id = (localElevated_ ? kMenuShellAdminBase : kMenuShellNormalBase) + static_cast<UINT>(i);
        AppendMenuW(hMenu, MF_STRING, id, lbl.c_str());
      }
    } else if (isUnixHost()) {
      AppendMenuW(hMenu, MF_STRING | MF_GRAYED, 0, L"新建普通桌面用户终端（默认）");
      for (size_t i = 0; i < list.size() && i < 20; ++i) {
        std::wstring lbl = utf8ToWideStr(list[i].label) + (i == 0 ? L"\t默认" : L"\t用户");
        AppendMenuW(hMenu, MF_STRING, kMenuShellNormalBase + i, lbl.c_str());
      }
      AppendMenuW(hMenu, MF_SEPARATOR, 0, nullptr);
      AppendMenuW(hMenu, MF_STRING | MF_GRAYED, 0, L"新建 root 管理员终端");
      for (size_t i = 0; i < list.size() && i < 20; ++i) {
        std::wstring lbl = utf8ToWideStr(list[i].label) + L"\troot";
        AppendMenuW(hMenu, MF_STRING, kMenuShellAdminBase + i, lbl.c_str());
      }
      AppendMenuW(hMenu, MF_SEPARATOR, 0, nullptr);
      std::wstring forceLbl = L"使用指定 " + hostOsLabelW() + L" 账号新建...";
      AppendMenuW(hMenu, MF_STRING, kMenuForceLogon, forceLbl.c_str());
    } else {
      AppendMenuW(hMenu, MF_STRING | MF_GRAYED, 0, L"新建管理员终端（默认）");
      for (size_t i = 0; i < list.size() && i < 20; ++i) {
        std::wstring lbl = utf8ToWideStr(list[i].label) + (i == 0 ? L"\t默认" : L"\t管理员");
        AppendMenuW(hMenu, MF_STRING, kMenuShellAdminBase + i, lbl.c_str());
      }
      AppendMenuW(hMenu, MF_SEPARATOR, 0, nullptr);
      AppendMenuW(hMenu, MF_STRING | MF_GRAYED, 0, L"新建普通桌面用户终端");
      for (size_t i = 0; i < list.size() && i < 20; ++i) {
        std::wstring lbl = utf8ToWideStr(list[i].label) + L"\t普通";
        AppendMenuW(hMenu, MF_STRING, kMenuShellNormalBase + i, lbl.c_str());
      }
      AppendMenuW(hMenu, MF_SEPARATOR, 0, nullptr);
      AppendMenuW(hMenu, MF_STRING, kMenuForceLogon, L"使用指定 Windows 账号新建...");
    }

    float s = renderer_.dpiScale();
    POINT pt{static_cast<LONG>(dipX * s), static_cast<LONG>(dipY * s)};
    ClientToScreen(hwnd_, &pt);
    UINT cmd = TrackPopupMenu(hMenu, TPM_RETURNCMD | TPM_LEFTALIGN | TPM_TOPALIGN, pt.x, pt.y, 0, hwnd_, nullptr);
    DestroyMenu(hMenu);
    if (cmd == kMenuForceLogon) {
      openCredDialog(L"使用指定 " + hostOsLabelW() + L" 账号启动终端",
                     savedUser_.empty() ? defaultUser_ : savedUser_, {true, "", !isUnixHost(), true});
    } else if (cmd >= kMenuShellAdminBase && cmd < kMenuShellAdminBase + list.size()) {
      const auto& sh = list[cmd - kMenuShellAdminBase];
      createTab("create", "", sh.id, true, formatDefaultTitle(sh.label, true), false, true, TabStatus::Connecting);
    } else if (cmd >= kMenuShellNormalBase && cmd < kMenuShellNormalBase + list.size()) {
      const auto& sh = list[cmd - kMenuShellNormalBase];
      createTab("create", "", sh.id, false, formatDefaultTitle(sh.label, false), false, true, TabStatus::Connecting);
    }
  }

  void beginRenameTab(uint32_t localId) {
    closeRenameEdit(false);
    auto* t = getTab(localId);
    if (!t) return;
    D2D1_RECT_F r = renderer_.tabTitleRect(localId);
    if (r.right <= r.left + 8.0f) return;
    float s = renderer_.dpiScale();
    editingTabId_ = localId;
    std::wstring initTxt = utf8ToWideStr(t->hasCustomTitle ? t->customTitle : t->title);
    editHwnd_ = CreateWindowExW(
        0, L"EDIT", initTxt.c_str(),
        WS_CHILD | WS_VISIBLE | ES_AUTOHSCROLL,
        static_cast<int>(std::lround((r.left + 4.0f) * s)),
        static_cast<int>(std::lround((r.top + 2.0f) * s)),
        static_cast<int>(std::lround(std::max(24.0f, (r.right - r.left) - 8.0f) * s)),
        static_cast<int>(std::lround(std::max(14.0f, (r.bottom - r.top) - 4.0f) * s)),
        hwnd_, reinterpret_cast<HMENU>(static_cast<INT_PTR>(kIdRenameEdit)), hInst_, nullptr);
    if (!editHwnd_) { editingTabId_ = 0; return; }
    updateRenameBrush();
    SetWindowLongPtrW(editHwnd_, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(this));
    origEditProc_ = reinterpret_cast<WNDPROC>(SetWindowLongPtrW(editHwnd_, GWLP_WNDPROC, reinterpret_cast<LONG_PTR>(&TermApp::editSubclassProc)));
    HFONT hf = CreateFontW(-static_cast<int>(std::lround(12.0f * s)), 0, 0, 0, FW_NORMAL, FALSE, FALSE, FALSE,
                           DEFAULT_CHARSET, 0, 0, CLEARTYPE_QUALITY, 0, L"Microsoft YaHei UI");
    if (hf) SendMessageW(editHwnd_, WM_SETFONT, reinterpret_cast<WPARAM>(hf), TRUE);
    SendMessageW(editHwnd_, EM_SETMARGINS, EC_LEFTMARGIN | EC_RIGHTMARGIN,
                 MAKELPARAM(static_cast<WORD>(std::max(1, static_cast<int>(std::lround(2.0f * s)))),
                            static_cast<WORD>(std::max(1, static_cast<int>(std::lround(2.0f * s))))));
    editFont_ = hf;
    SetFocus(editHwnd_);
    SendMessageW(editHwnd_, EM_SETSEL, 0, -1);
    repaint();
  }

  void closeRenameEdit(bool commit) {
    if (!editHwnd_) return;
    HWND ed = editHwnd_;
    uint32_t lid = editingTabId_;
    editHwnd_ = nullptr;
    editingTabId_ = 0;
    std::wstring val;
    if (commit) {
      int len = GetWindowTextLengthW(ed);
      val.resize(static_cast<size_t>(std::max(0, len)));
      if (len > 0) GetWindowTextW(ed, val.data(), len + 1);
    }
    DestroyWindow(ed);
    if (editFont_) { DeleteObject(editFont_); editFont_ = nullptr; }
    if (editBgBrush_) { DeleteObject(editBgBrush_); editBgBrush_ = nullptr; }
    if (commit) {
      auto* t = getTab(lid);
      if (t) {
        std::string clean = wideToUtf8(val);
        while (!clean.empty() && (clean.front() == ' ' || clean.front() == '\t')) clean.erase(clean.begin());
        while (!clean.empty() && (clean.back() == ' ' || clean.back() == '\t')) clean.pop_back();
        if (clean.empty()) {
          t->hasCustomTitle = false;
          t->customTitle.clear();
          t->title = t->autoTitle;
        } else {
          t->hasCustomTitle = true;
          t->customTitle = clean;
          t->title = clean;
        }
        if (!t->sessionId.empty()) {
          auto obj = ldq::json::Value::object();
          obj.objVal["localId"] = ldq::json::Value::number(lid);
          obj.objVal["sessionId"] = ldq::json::Value::string(t->sessionId);
          obj.objVal["title"] = ldq::json::Value::string(clean);
          pipe_.sendJson(kMsgTabRename, ldq::json::stringify(obj));
        }
        if (lid == activeTabId_) updateWindowTitle();
      }
    }
    SetFocus(hwnd_);
    repaint();
  }

  void openCredDialog(const std::wstring& title, const std::string& defUser, PendingCredAction pending) {
    closeCredDialog();
    pendingCred_ = std::move(pending);
    WNDCLASSEXW wc{};
    wc.cbSize = sizeof(wc);
    wc.lpfnWndProc = &TermApp::credWndProcStatic;
    wc.hInstance = hInst_;
    wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
    wc.hbrBackground = reinterpret_cast<HBRUSH>(COLOR_BTNFACE + 1);
    wc.lpszClassName = L"LdqTermCredDialog";
    RegisterClassExW(&wc);

    RECT pr{};
    GetWindowRect(hwnd_, &pr);
    int dw = 400, dh = 278;
    int dx = pr.left + ((pr.right - pr.left) - dw) / 2;
    int dy = pr.top + ((pr.bottom - pr.top) - dh) / 2;
    credHwnd_ = CreateWindowExW(
        WS_EX_DLGMODALFRAME, wc.lpszClassName, title.c_str(),
        WS_POPUP | WS_CAPTION | WS_SYSMENU | WS_VISIBLE,
        dx, dy, dw, dh, hwnd_, nullptr, hInst_, this);
    if (!credHwnd_) return;

    auto mk = [&](const wchar_t* cls, const wchar_t* txt, DWORD style, int x, int y, int w, int h, int id) {
      return CreateWindowExW(0, cls, txt, WS_CHILD | WS_VISIBLE | style, x, y, w, h,
                             credHwnd_, reinterpret_cast<HMENU>(static_cast<INT_PTR>(id)), hInst_, nullptr);
    };
    std::wstring userLbl = isUnixHost() ? (hostOsLabelW() + L" 用户名：") : L"用户名（Microsoft 账户请填密码，不支持 PIN）：";
    std::wstring domLbl = isUnixHost() ? (L"域（" + hostOsLabelW() + L" 本地账号留空）：") : L"域（本地账户留空）：";
    mk(L"STATIC", userLbl.c_str(), 0, 18, 14, 356, 18, 0);
    HWND hUser = mk(L"EDIT", utf8ToWideStr(defUser).c_str(), WS_BORDER | WS_TABSTOP | ES_AUTOHSCROLL, 18, 34, 350, 26, kIdCredUser);
    mk(L"STATIC", L"密码：", 0, 18, 68, 350, 18, 0);
    HWND hPass = mk(L"EDIT", L"", WS_BORDER | WS_TABSTOP | ES_PASSWORD | ES_AUTOHSCROLL, 18, 86, 350, 26, kIdCredPass);
    mk(L"STATIC", domLbl.c_str(), 0, 18, 120, 350, 18, 0);
    mk(L"EDIT", utf8ToWideStr(savedDomain_).c_str(), WS_BORDER | WS_TABSTOP | ES_AUTOHSCROLL, 18, 138, 350, 26, kIdCredDomain);
    HWND hElev = mk(L"BUTTON", isUnixHost() ? L"以 root 身份运行终端" : L"以管理员身份运行终端", BS_AUTOCHECKBOX | WS_TABSTOP, 18, 174, 180, 22, kIdCredElevated);
    SendMessageW(hElev, BM_SETCHECK, pendingCred_.elevated ? BST_CHECKED : BST_UNCHECKED, 0);
    HWND hSave = mk(L"BUTTON", L"在控制端加密保存凭证", BS_AUTOCHECKBOX | WS_TABSTOP, 200, 174, 170, 22, kIdCredSave);
    SendMessageW(hSave, BM_SETCHECK, BST_CHECKED, 0);
    if (hasSavedCreds_) {
      mk(L"BUTTON", L"清除凭证", WS_TABSTOP, 18, 206, 84, 28, kIdCredClear);
    }
    mk(L"BUTTON", L"取消", WS_TABSTOP, 198, 206, 80, 28, kIdCredCancel);
    mk(L"BUTTON", L"确认", BS_DEFPUSHBUTTON | WS_TABSTOP, 288, 206, 80, 28, kIdCredOk);

    EnableWindow(hwnd_, FALSE);
    SetFocus(defUser.empty() ? hUser : hPass);
  }

  void closeCredDialog() {
    if (credHwnd_) {
      HWND h = credHwnd_;
      credHwnd_ = nullptr;
      DestroyWindow(h);
      EnableWindow(hwnd_, TRUE);
      SetFocus(hwnd_);
    }
  }

  void submitCredDialog() {
    if (!credHwnd_) return;
    auto readText = [&](int id) {
      HWND h = GetDlgItem(credHwnd_, id);
      int n = GetWindowTextLengthW(h);
      std::wstring w(static_cast<size_t>(std::max(0, n)), L'\0');
      if (n > 0) GetWindowTextW(h, w.data(), n + 1);
      return wideToUtf8(w);
    };
    std::string user = readText(kIdCredUser);
    std::string pass = readText(kIdCredPass);
    std::string dom = readText(kIdCredDomain);
    bool elev = SendMessageW(GetDlgItem(credHwnd_, kIdCredElevated), BM_GETCHECK, 0, 0) == BST_CHECKED;
    bool save = SendMessageW(GetDlgItem(credHwnd_, kIdCredSave), BM_GETCHECK, 0, 0) == BST_CHECKED;
    if (user.empty() || pass.empty()) {
      std::wstring msg = L"请输入 " + hostOsLabelW() + L" 用户名和密码。";
      MessageBoxW(credHwnd_, msg.c_str(), L"提示", MB_OK | MB_ICONWARNING);
      return;
    }
    if (save) {
      auto obj = ldq::json::Value::object();
      obj.objVal["username"] = ldq::json::Value::string(user);
      obj.objVal["password"] = ldq::json::Value::string(pass);
      obj.objVal["domain"] = ldq::json::Value::string(dom);
      obj.objVal["clear"] = ldq::json::Value::boolean(false);
      pipe_.sendJson(kMsgSaveCreds, ldq::json::stringify(obj));
    }
    PendingCredAction pa = pendingCred_;
    closeCredDialog();
    if (pa.createAfter) {
      createTab("create", "", pa.shell, elev, formatDefaultTitle(defaultShellLabel(), elev),
                false, true, TabStatus::Connecting, user, pass, dom, pa.forceLogon);
    }
  }

  void clearSavedCreds() {
    auto obj = ldq::json::Value::object();
    obj.objVal["clear"] = ldq::json::Value::boolean(true);
    pipe_.sendJson(kMsgSaveCreds, ldq::json::stringify(obj));
    closeCredDialog();
  }

  void handlePanelHit(const HitRegion& hr) {
    switch (hr.kind) {
      case HitKind::PanelSurface:
        // Stay open when clicking empty space inside the panel.
        break;
      case HitKind::FontSearchBox:
        if (fontSearchHwnd_) SetFocus(fontSearchHwnd_);
        break;
      case HitKind::FontSearchClear:
        if (fontSearchHwnd_) {
          SetWindowTextW(fontSearchHwnd_, L"");
          SetFocus(fontSearchHwnd_);
        } else if (!fontSearchQuery_.empty()) {
          fontSearchQuery_.clear();
          panelScrollY_ = 0.0f;
          repaint();
        }
        break;
      case HitKind::PanelBackdrop:
      case HitKind::PanelCollapse:
        closePanel();
        repaint();
        break;
      case HitKind::PanelBack:
        setPanelPage((panelPage_ == PanelPage::FontLatin || panelPage_ == PanelPage::FontCjk)
                         ? PanelPage::Display
                         : PanelPage::Home);
        repaint();
        break;
      case HitKind::TileExit:
        closePanel();
        PostMessageW(hwnd_, WM_CLOSE, 0, 0);
        break;
      case HitKind::TileNewTab: {
        closePanel();
        std::string sh = shells_.empty() ? "" : shells_[0].id;
        std::string lb = defaultShellLabel();
        bool defElev = defaultNewTabElevated();
        createTab("create", "", sh, defElev, formatDefaultTitle(lb, defElev), false, true, TabStatus::Connecting);
        break;
      }
      case HitKind::TileSync:
      case HitKind::SessionSync:
        closePanel();
        requestSyncSessions(false);
        break;
      case HitKind::ChipCtrlC:
        closePanel();
        if (auto* t = getActiveTab(); t && t->status == TabStatus::Connected) {
          pipe_.sendTabInput(t->localId, "\x03", 1);
        }
        repaint();
        break;
      case HitKind::ChipCopy:
        closePanel();
        if (auto* t = getActiveTab(); t && t->buf && t->buf->hasSelection()) {
          setClipboardUtf8(hwnd_, t->buf->getSelectedTextUtf8());
          t->buf->clearSelection();
          showToast(L"已复制到剪贴板");
        }
        repaint();
        break;
      case HitKind::ChipPaste:
        closePanel();
        if (auto* t = getActiveTab(); t && t->buf && t->status == TabStatus::Connected) {
          handlePasteIntoTab(t, false);
        }
        repaint();
        break;
      case HitKind::ChipSelectAll:
        closePanel();
        if (auto* t = getActiveTab(); t && t->buf) t->buf->selectAll();
        repaint();
        break;
      case HitKind::NavDisplay:
        setPanelPage(PanelPage::Display);
        repaint();
        break;
      case HitKind::NavNotify:
        setPanelPage(PanelPage::Notify);
        repaint();
        break;
      case HitKind::NotifyEnabled:
        prefs_.notifyEnabled = !prefs_.notifyEnabled;
        if (!prefs_.notifyEnabled) {
          stopWindowFlash();
          removeTrayNotifyIcon();
        }
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::NotifyAttention:
        prefs_.notifyAttention = !prefs_.notifyAttention;
        if (!prefs_.notifyAttention) stopWindowFlash();
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::NotifyDesktop:
        prefs_.notifyDesktop = !prefs_.notifyDesktop;
        if (!prefs_.notifyDesktop) removeTrayNotifyIcon();
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::NotifyTabBadge:
        prefs_.notifyTabBadge = !prefs_.notifyTabBadge;
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::NotifySound:
        prefs_.notifySound = !prefs_.notifySound;
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::NotifyOnBell:
        prefs_.notifyOnBell = !prefs_.notifyOnBell;
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::NavNetwork:
        netDraftDirty_ = false;
        netDraftMode_ = netState_.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
        netDraftPoolIds_ = netState_.relayPoolIds;
        setPanelPage(PanelPage::Network);
        repaint();
        break;
      case HitKind::NavSession:
        setPanelPage(PanelPage::Session);
        repaint();
        break;
      case HitKind::NetQuickSwitch: {
        auto obj = ldq::json::Value::object();
        obj.objVal["kind"] = ldq::json::Value::string(hr.data);
        obj.objVal["addr"] = ldq::json::Value::string("");
        pipe_.sendJson(kMsgSwitchRoute, ldq::json::stringify(obj));
        showToast(L"正在切换通信线路...");
        repaint();
        break;
      }
      case HitKind::NetReconnect:
        pipe_.sendJson(kMsgReconnect, "{}");
        showToast(L"正在重新连接...");
        repaint();
        break;
      case HitKind::NetRouteRow: {
        size_t tab = hr.data.find('\t');
        std::string kind = (tab == std::string::npos) ? hr.data : hr.data.substr(0, tab);
        std::string addr = (tab == std::string::npos) ? "" : hr.data.substr(tab + 1);
        auto obj = ldq::json::Value::object();
        obj.objVal["kind"] = ldq::json::Value::string(kind);
        obj.objVal["addr"] = ldq::json::Value::string(addr);
        pipe_.sendJson(kMsgSwitchRoute, ldq::json::stringify(obj));
        showToast(L"正在切换通信线路...");
        repaint();
        break;
      }
      case HitKind::NetToggleProto:
        netProtoExpanded_ = !netProtoExpanded_;
        repaint();
        break;
      case HitKind::NetModeP2P:
        netDraftMode_ = "P2P_FIRST";
        netDraftDirty_ = true;
        repaint();
        break;
      case HitKind::NetModeRelay:
        netDraftMode_ = "RELAY_ONLY";
        netDraftDirty_ = true;
        repaint();
        break;
      case HitKind::NetToggleAutoSwitch: {
        bool nextVal = !netState_.autoSwitchRelay;
        netState_.autoSwitchRelay = nextVal;
        auto obj = ldq::json::Value::object();
        obj.objVal["autoSwitchRelay"] = ldq::json::Value::boolean(nextVal);
        obj.objVal["reconnectNow"] = ldq::json::Value::boolean(false);
        pipe_.sendJson(kMsgApplyNetCfg, ldq::json::stringify(obj));
        repaint();
        break;
      }
      case HitKind::NetRelayChip: {
        auto it = std::find(netDraftPoolIds_.begin(), netDraftPoolIds_.end(), hr.data);
        if (it != netDraftPoolIds_.end()) netDraftPoolIds_.erase(it);
        else netDraftPoolIds_.push_back(hr.data);
        netDraftDirty_ = true;
        repaint();
        break;
      }
      case HitKind::NetCancel:
        netDraftDirty_ = false;
        netDraftMode_ = netState_.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
        netDraftPoolIds_ = netState_.relayPoolIds;
        repaint();
        break;
      case HitKind::NetApply: {
        auto obj = ldq::json::Value::object();
        obj.objVal["transportMode"] = ldq::json::Value::string(netDraftMode_);
        auto arr = ldq::json::Value::array();
        for (const auto& id : netDraftPoolIds_) arr.arrVal.push_back(ldq::json::Value::string(id));
        obj.objVal["relayPoolIds"] = arr;
        obj.objVal["reconnectNow"] = ldq::json::Value::boolean(true);
        pipe_.sendJson(kMsgApplyNetCfg, ldq::json::stringify(obj));
        netDraftDirty_ = false;
        showToast(L"已应用新通道参数，正在重连...");
        repaint();
        break;
      }
      case HitKind::NavFontLatin:
        setPanelPage(PanelPage::FontLatin);
        repaint();
        break;
      case HitKind::NavFontCjk:
        setPanelPage(PanelPage::FontCjk);
        repaint();
        break;
      case HitKind::FontItemLatin:
        prefs_.termFontLatin = hr.data;
        savePrefs(prefs_);
        renderer_.updateFonts(prefs_.fontSizePt, prefs_.termFontLatin, prefs_.termFontCjk);
        syncAllTabSizes(false);
        setPanelPage(PanelPage::Display);
        showToast(hr.data.empty() ? L"英文字体已恢复默认" : (L"英文字体：" + utf8ToWideStr(hr.data)));
        repaint();
        break;
      case HitKind::FontItemCjk:
        prefs_.termFontCjk = hr.data;
        savePrefs(prefs_);
        renderer_.updateFonts(prefs_.fontSizePt, prefs_.termFontLatin, prefs_.termFontCjk);
        setPanelPage(PanelPage::Display);
        showToast(hr.data.empty() ? L"中文字体已恢复默认" : (L"中文字体：" + utf8ToWideStr(hr.data)));
        repaint();
        break;
      case HitKind::FontDec:
        setFontSize(prefs_.fontSizePt - 0.5f);
        break;
      case HitKind::FontInc:
        setFontSize(prefs_.fontSizePt + 0.5f);
        break;
      case HitKind::LineHeightDec: {
        float base = prefs_.lineHeight > 0.0f ? prefs_.lineHeight : renderer_.naturalLineHeightFactor();
        float snapped = std::round(base * 20.0f) / 20.0f;
        setLineHeight(std::clamp(snapped - 0.05f, 0.90f, 2.20f));
        break;
      }
      case HitKind::LineHeightInc: {
        float base = prefs_.lineHeight > 0.0f ? prefs_.lineHeight : renderer_.naturalLineHeightFactor();
        float snapped = std::round(base * 20.0f) / 20.0f;
        setLineHeight(std::clamp(snapped + 0.05f, 0.90f, 2.20f));
        break;
      }
      case HitKind::LineHeightReset:
        if (prefs_.lineHeight > 0.0f) setLineHeight(0.0f);
        break;
      case HitKind::CellWidthDec: {
        float base = prefs_.cellWidth > 0.0f ? prefs_.cellWidth : renderer_.naturalCellWidthFactor();
        float snapped = std::round(base * 50.0f) / 50.0f;
        setCellWidth(std::clamp(snapped - 0.02f, 0.46f, 0.90f));
        break;
      }
      case HitKind::CellWidthInc: {
        float base = prefs_.cellWidth > 0.0f ? prefs_.cellWidth : renderer_.naturalCellWidthFactor();
        float snapped = std::round(base * 50.0f) / 50.0f;
        setCellWidth(std::clamp(snapped + 0.02f, 0.46f, 0.90f));
        break;
      }
      case HitKind::CellWidthReset:
        if (prefs_.cellWidth > 0.0f) setCellWidth(0.0f);
        break;
      case HitKind::FontSlider:
        sliderDragging_ = true;
        SetCapture(hwnd_);
        break;
      case HitKind::CursorBar:
        prefs_.cursorStyle = "bar";
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::CursorBlock:
        prefs_.cursorStyle = "block";
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::CursorUnderline:
        prefs_.cursorStyle = "underline";
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::AutoCopySwitch:
        prefs_.autoCopySelection = !prefs_.autoCopySelection;
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::InlineSuggestSwitch:
        prefs_.inlineSuggestEnabled = !prefs_.inlineSuggestEnabled;
        savePrefs(prefs_);
        repaint();
        break;
      case HitKind::ThemeFollow:
        prefs_.themeOverride = "follow";
        prefs_.colorSchemeId = "auto";
        savePrefs(prefs_);
        applyThemeAndScheme();
        break;
      case HitKind::ThemeDark: {
        auto* cur = findColorScheme(prefs_.colorSchemeId);
        prefs_.themeOverride = "dark";
        if (!cur || cur->isLight) prefs_.colorSchemeId = "auto";
        savePrefs(prefs_);
        applyThemeAndScheme();
        break;
      }
      case HitKind::ThemeLight: {
        auto* cur = findColorScheme(prefs_.colorSchemeId);
        prefs_.themeOverride = "light";
        if (!cur || !cur->isLight) prefs_.colorSchemeId = "auto";
        savePrefs(prefs_);
        applyThemeAndScheme();
        break;
      }
      case HitKind::ContrastOff:
        prefs_.contrastBoost = "off";
        savePrefs(prefs_);
        applyThemeAndScheme();
        break;
      case HitKind::ContrastBalanced:
        prefs_.contrastBoost = "balanced";
        savePrefs(prefs_);
        applyThemeAndScheme();
        break;
      case HitKind::ContrastHigh:
        prefs_.contrastBoost = "high";
        savePrefs(prefs_);
        applyThemeAndScheme();
        break;
      case HitKind::SchemeChip:
        if (auto* sc = findColorScheme(hr.data)) {
          prefs_.colorSchemeId = sc->id;
          prefs_.themeOverride = sc->isLight ? "light" : "dark";
          savePrefs(prefs_);
          applyThemeAndScheme();
        }
        break;
      case HitKind::CredManage:
        closePanel();
        openCredDialog(L"管理加密登录凭证", savedUser_.empty() ? defaultUser_ : savedUser_, {false, "", true, false});
        repaint();
        break;
      case HitKind::ForceLogon:
        closePanel();
        openCredDialog(L"使用指定 " + hostOsLabelW() + L" 账号启动终端",
                       savedUser_.empty() ? defaultUser_ : savedUser_, {true, "", !isUnixHost(), true});
        repaint();
        break;
      default:
        break;
    }
  }

  void updateSliderFromX(float dipX) {
    const auto& r = renderer_.fontSliderRect();
    if (r.right <= r.left) return;
    float frac = std::clamp((dipX - r.left) / (r.right - r.left), 0.0f, 1.0f);
    setFontSize(5.0f + frac * 19.0f);
  }

  int currentVTermMod() const {
    int mod = VTERM_MOD_NONE;
    if (GetKeyState(VK_SHIFT) & 0x8000) mod |= VTERM_MOD_SHIFT;
    if (GetKeyState(VK_MENU) & 0x8000) mod |= VTERM_MOD_ALT;
    if (GetKeyState(VK_CONTROL) & 0x8000) mod |= VTERM_MOD_CTRL;
    return mod;
  }

  bool handleKeyDown(WPARAM vk) {
    if (pasteModal_.open) {
      bool alt = (GetKeyState(VK_MENU) & 0x8000) != 0;
      if (alt && (vk == VK_F4 || vk == VK_SPACE)) return false;
      if (vk == VK_ESCAPE) {
        resolvePasteConfirmModal(0);
      } else if (vk == VK_RETURN) {
        resolvePasteConfirmModal(1);
      }
      return true;
    }

    bool ctrl = (GetKeyState(VK_CONTROL) & 0x8000) != 0;
    bool shift = (GetKeyState(VK_SHIFT) & 0x8000) != 0;
    bool alt = (GetKeyState(VK_MENU) & 0x8000) != 0;

    if (vk == VK_ESCAPE && panelOpen_) {
      if (termTileDragging_) {
        cancelTermTileReorder(true);
        if (GetCapture() == hwnd_) ReleaseCapture();
        repaint();
        return true;
      }
      closePanel();
      repaint();
      return true;
    }
    // While an IME composition is active, let the IME handle editing/cancellation keys
    // instead of forwarding Ctrl+C/Esc/Backspace/Enter prematurely to the remote terminal.
    if (!imeCompStr_.empty()) {
      return false;
    }
    if (ctrl && shift && vk == 'T') {
      std::string sh = shells_.empty() ? "" : shells_[0].id;
      std::string lb = defaultShellLabel();
      bool defElev = defaultNewTabElevated();
      createTab("create", "", sh, defElev, formatDefaultTitle(lb, defElev), false, true, TabStatus::Connecting);
      return true;
    }
    if (ctrl && shift && vk == 'W') {
      if (auto* t = getActiveTab()) closeAndKillTab(t->localId);
      return true;
    }
    if (ctrl && !alt && vk == VK_TAB && tabs_.size() > 1) {
      cycleTab(shift ? -1 : 1);
      return true;
    }
    if (ctrl && !alt && !shift && vk >= '1' && vk <= '9') {
      size_t idx = static_cast<size_t>(vk - '1');
      if (idx < tabs_.size()) {
        activateTab(tabs_[idx]->localId);
        return true;
      }
    }
    if (ctrl && !alt && (vk == VK_OEM_PLUS || vk == VK_ADD)) {
      setFontSize(prefs_.fontSizePt + 0.5f);
      return true;
    }
    if (ctrl && !alt && !shift && (vk == VK_OEM_MINUS || vk == VK_SUBTRACT)) {
      setFontSize(prefs_.fontSizePt - 0.5f);
      return true;
    }
    if (ctrl && !alt && !shift && (vk == '0' || vk == VK_NUMPAD0)) {
      setFontSize(10.5f);
      return true;
    }

    auto* t = getActiveTab();
    if (!t || !t->buf) return false;
    if (ctrl && shift && !alt && vk == 'A') {
      t->buf->selectAll();
      repaint();
      return true;
    }
    if (alt && shift && !ctrl && vk == 'C') {
      if (t->buf->hasSelection()) {
        setClipboardUtf8(hwnd_, t->buf->getSelectedTextUtf8(true));
        t->buf->clearSelection();
        showToast(L"已单行复制到剪贴板");
        repaint();
        return true;
      }
    }
    if ((ctrl && !alt && !shift && vk == 'C') || (ctrl && shift && vk == 'C') || (ctrl && vk == VK_INSERT)) {
      if (t->buf->hasSelection()) {
        setClipboardUtf8(hwnd_, t->buf->getSelectedTextUtf8());
        t->buf->clearSelection();
        showToast(L"已复制到剪贴板");
        repaint();
        return true;
      }
      // Match Windows Terminal: Ctrl+C copies when text is selected, otherwise sends SIGINT (0x03).
      if (shift || vk == VK_INSERT) return false;
    }
    if ((ctrl && shift && vk == 'V') || (shift && vk == VK_INSERT)) {
      if (t->status == TabStatus::Connected) {
        handlePasteIntoTab(t, false);
      }
      return true;
    }
    if (ctrl && !alt && !shift && vk == 'V') {
      if (t->status == TabStatus::Connected) {
        // Match Windows Terminal (and fix Win+V clipboard history): paste controller text,
        // or upload clipboard image/file and bracketed-paste its remote path; only fall
        // through to raw 0x16 (^V) when the clipboard holds neither text nor image/files.
        if (handlePasteIntoTab(t, true)) {
          return true;
        }
      }
    }
    if (t->status != TabStatus::Connected) return false;

    if (vk == VK_BACK) {
      resetCursorBlink();
      t->buf->scrollToBottom();
      if ((shift || alt) && t->buf->win32InputMode()) {
        t->buf->sendKey(VTERM_KEY_BACKSPACE, currentVTermMod());
        return true;
      }
      // Match Windows Terminal & ConPTY (and Android TerminalInputTranslator):
      // Ctrl+Backspace sends BS (0x08), which ConPTY maps to Ctrl+VK_BACK (PSReadLine BackwardKillWord).
      if (ctrl && alt) {
        pipe_.sendTabInput(t->localId, "\x1b\x08", 2);
      } else if (ctrl) {
        pipe_.sendTabInput(t->localId, "\x08", 1);
      } else if (alt) {
        pipe_.sendTabInput(t->localId, "\x1b\x7f", 2);
      } else {
        pipe_.sendTabInput(t->localId, "\x7f", 1);
      }
      return true;
    }
    int vmod = currentVTermMod();
    int vkey = VTERM_KEY_NONE;
    switch (vk) {
      case VK_RETURN: vkey = VTERM_KEY_ENTER; break;
      case VK_TAB: vkey = VTERM_KEY_TAB; break;
      case VK_ESCAPE: vkey = VTERM_KEY_ESCAPE; break;
      case VK_UP: vkey = VTERM_KEY_UP; break;
      case VK_DOWN: vkey = VTERM_KEY_DOWN; break;
      case VK_LEFT: vkey = VTERM_KEY_LEFT; break;
      case VK_RIGHT: vkey = VTERM_KEY_RIGHT; break;
      case VK_INSERT: vkey = VTERM_KEY_INS; break;
      case VK_DELETE: vkey = VTERM_KEY_DEL; break;
      case VK_HOME: vkey = VTERM_KEY_HOME; break;
      case VK_END: vkey = VTERM_KEY_END; break;
      case VK_PRIOR: vkey = VTERM_KEY_PAGEUP; break;
      case VK_NEXT: vkey = VTERM_KEY_PAGEDOWN; break;
      case VK_F1: case VK_F2: case VK_F3: case VK_F4:
      case VK_F5: case VK_F6: case VK_F7: case VK_F8:
      case VK_F9: case VK_F10: case VK_F11: case VK_F12:
        vkey = VTERM_KEY_FUNCTION(static_cast<int>(vk - VK_F1 + 1));
        break;
      default: break;
    }
    if (prefs_.inlineSuggestEnabled && vkey == VTERM_KEY_RIGHT && !shift && !alt &&
        t->buf->canAcceptGhostAtCursor()) {
      std::string accepted = ctrl ? t->buf->consumeGhostNextWord() : t->buf->consumeGhostAll();
      if (!accepted.empty()) {
        resetCursorBlink();
        t->buf->scrollToBottom();
        pipe_.sendTabInput(t->localId, accepted.data(), accepted.size());
        repaint();
        return true;
      }
    }
    if (vkey != VTERM_KEY_NONE) {
      if (vkey == VTERM_KEY_ENTER || vkey == VTERM_KEY_ESCAPE || vkey == VTERM_KEY_TAB) {
        t->buf->clearGhostSuggestion();
      }
      resetCursorBlink();
      t->buf->scrollToBottom();
      t->buf->sendKey(vkey, vmod);
      return true;
    }
    if (ctrl && !alt && vk >= 'A' && vk <= 'Z') {
      t->buf->clearGhostSuggestion();
      resetCursorBlink();
      t->buf->scrollToBottom();
      if (shift && t->buf->win32InputMode()) {
        t->buf->sendUnichar(static_cast<uint32_t>(vk), vmod);
      } else {
        char ch = static_cast<char>(vk - 'A' + 1);
        pipe_.sendTabInput(t->localId, &ch, 1);
      }
      return true;
    }
    if (vk == VK_SPACE && !alt && ((ctrl && shift) || (shift && !ctrl && t->buf->win32InputMode()))) {
      t->buf->clearGhostSuggestion();
      resetCursorBlink();
      t->buf->scrollToBottom();
      t->buf->sendUnichar(' ', vmod);
      return true;
    }
    if (ctrl && !alt && vk == VK_SPACE) {
      char ch = 0;
      t->buf->scrollToBottom();
      pipe_.sendTabInput(t->localId, &ch, 1);
      return true;
    }
    if (ctrl && !alt && vk == VK_OEM_4) {
      t->buf->clearGhostSuggestion();
      resetCursorBlink();
      t->buf->scrollToBottom();
      t->buf->sendKey(VTERM_KEY_ESCAPE, VTERM_MOD_NONE);
      return true;
    }
    if (ctrl && !alt && vk == VK_OEM_5) {
      char ch = 0x1C;
      t->buf->scrollToBottom();
      pipe_.sendTabInput(t->localId, &ch, 1);
      return true;
    }
    if (ctrl && !alt && vk == VK_OEM_6) {
      char ch = 0x1D;
      t->buf->scrollToBottom();
      pipe_.sendTabInput(t->localId, &ch, 1);
      return true;
    }
    if (ctrl && shift && !alt && vk == '6') {
      char ch = 0x1E;
      t->buf->scrollToBottom();
      pipe_.sendTabInput(t->localId, &ch, 1);
      return true;
    }
    if (ctrl && !alt && (vk == VK_OEM_2 || (shift && vk == VK_OEM_MINUS))) {
      char ch = 0x1F;
      t->buf->scrollToBottom();
      pipe_.sendTabInput(t->localId, &ch, 1);
      return true;
    }
    return false;
  }

  void openTerminalUrl(const std::string& url) {
    if (url.empty()) return;
    if (asciiStartsWithCI(url, "file://")) {
      std::string winPath = fileUriToWindowsPath(url);
      if (winPath.empty()) return;
      std::wstring wpath = utf8ToWideStr(winPath);
      DWORD attrs = GetFileAttributesW(wpath.c_str());
      if (attrs == INVALID_FILE_ATTRIBUTES) {
        showToast(localMode_ ? (L"文件不存在: " + wpath) : (L"该文件不在本机: " + wpath));
        return;
      }
      ShellExecuteW(nullptr, L"open", wpath.c_str(), nullptr, nullptr, SW_SHOWNORMAL);
      return;
    }
    if (asciiStartsWithCI(url, "http://") || asciiStartsWithCI(url, "https://")) {
      ShellExecuteW(nullptr, L"open", utf8ToWideStr(url).c_str(), nullptr, nullptr, SW_SHOWNORMAL);
    }
  }

  void updateHoverUrl(int row, int startCol, int endCol) {
    if (hoverUrlRow_ == row && hoverUrlStartCol_ == startCol && hoverUrlEndCol_ == endCol) return;
    hoverUrlRow_ = row;
    hoverUrlStartCol_ = startCol;
    hoverUrlEndCol_ = endCol;
    repaint();
  }

  LRESULT wndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
      case WM_NCCALCSIZE:
        if (wp) {
          if (IsZoomed(hwnd)) {
            auto* ncc = reinterpret_cast<NCCALCSIZE_PARAMS*>(lp);
            HMONITOR hm = MonitorFromRect(&ncc->rgrc[0], MONITOR_DEFAULTTONEAREST);
            if (!hm) hm = MonitorFromWindow(hwnd, MONITOR_DEFAULTTONEAREST);
            MONITORINFO mi{};
            mi.cbSize = sizeof(mi);
            if (GetMonitorInfoW(hm, &mi)) {
              ncc->rgrc[0] = mi.rcWork;
            }
          }
          return 0;
        }
        return 0;

      case WM_DWMCOMPOSITIONCHANGED:
        applyDwmTheme(true);
        return 0;

      // Do NOT swallow WM_NCPAINT/WM_NCACTIVATE or strip WS_CAPTION around WM_SETTEXT:
      // doing so triggers win32k's legacy custom-chrome fallback and permanently flips
      // DWMWA_NCRENDERING_ENABLED to FALSE, causing DWM to ignore DWMWA_BORDER_COLOR and
      // expose the maximized window's off-screen non-client overhang in taskbar previews.

      case WM_CAPTURECHANGED:
        if (reinterpret_cast<HWND>(lp) != hwnd) {
          pressedTitleBtnKind_ = HitKind::None;
          pressedTabCloseId_ = 0;
          selecting_ = false;
          selectMode_ = SelectMode::None;
          dragTabCandidateId_ = 0;
          tabDragging_ = false;
          tabReordered_ = false;
          tabDragOffsetX_ = 0.0f;
          orbPressed_ = false;
          orbDragging_ = false;
          sliderDragging_ = false;
          panelScrollDragging_ = false;
          scrollbarDragging_ = false;
          mouseReportedDown_ = false;
          cancelTermTileReorder(true);
        }
        return 0;

      case WM_NCHITTEST: {
        POINT pt{GET_X_LPARAM(lp), GET_Y_LPARAM(lp)};
        ScreenToClient(hwnd, &pt);
        RECT rc{};
        GetClientRect(hwnd, &rc);
        float s = renderer_.dpiScale();
        int border = IsZoomed(hwnd) ? 0 : static_cast<int>(std::ceil(6.0f * s));
        if (border > 0) {
          bool left = pt.x < border;
          bool right = pt.x >= rc.right - border;
          bool top = pt.y < border;
          bool bot = pt.y >= rc.bottom - border;
          if (top && left) return HTTOPLEFT;
          if (top && right) return HTTOPRIGHT;
          if (bot && left) return HTBOTTOMLEFT;
          if (bot && right) return HTBOTTOMRIGHT;
          if (top) return HTTOP;
          if (bot) return HTBOTTOM;
          if (left) return HTLEFT;
          if (right) return HTRIGHT;
        }
        HitRegion hr = renderer_.hitTest(pt.x / s, pt.y / s);
        if (hr.kind == HitKind::DragTitlebar) return HTCAPTION;
        return HTCLIENT;
      }

      case WM_DPICHANGED: {
        UINT newDpi = HIWORD(wp);
        auto* suggested = reinterpret_cast<RECT*>(lp);
        renderer_.updateDpi(newDpi);
        SetWindowPos(hwnd, nullptr, suggested->left, suggested->top,
                     suggested->right - suggested->left, suggested->bottom - suggested->top,
                     SWP_NOZORDER | SWP_NOACTIVATE);
        syncAllTabSizes();
        repaint();
        return 0;
      }

      case WM_ENTERSIZEMOVE:
        inSizeMove_ = true;
        return 0;

      case WM_EXITSIZEMOVE:
        inSizeMove_ = false;
        syncAllTabSizes(false);
        saveWindowSize();
        repaint();
        return 0;

      case WM_SIZE: {
        if (wp == SIZE_MINIMIZED) return 0;
        UINT w = LOWORD(lp), h = HIWORD(lp);
        if (w == 0 || h == 0) return 0;
        applyDwmTheme(false);
        renderer_.resize(w, h);
        // While dragging the border, keep libvterm/ConPTY dimensions steady so in-flight
        // ConPTY repaints never overflow a shrinking viewport; sync once on WM_EXITSIZEMOVE.
        if (!inSizeMove_) {
          syncAllTabSizes(false);
          saveWindowSize();
        }
        repaint();
        UpdateWindow(hwnd);
        return 0;
      }

      case WM_GETMINMAXINFO: {
        auto* mmi = reinterpret_cast<MINMAXINFO*>(lp);
        float s = renderer_.dpiScale();
        mmi->ptMinTrackSize.x = static_cast<LONG>(560 * s);
        mmi->ptMinTrackSize.y = static_cast<LONG>(360 * s);
        return 0;
      }

      case WM_ACTIVATE:
        if (LOWORD(wp) != WA_INACTIVE) {
          stopWindowFlash();
          if (auto* t = getActiveTab()) {
            t->hasNotification = false;
            if (trayNotifyTabId_ == t->localId) removeTrayNotifyIcon();
          }
          repaint();
        }
        break;

      case WM_SETFOCUS:
        focused_ = true;
        cursorBlinkOn_ = true;
        stopWindowFlash();
        if (auto* t = getActiveTab()) {
          t->hasNotification = false;
          if (trayNotifyTabId_ == t->localId) removeTrayNotifyIcon();
          if (t->buf) t->buf->setFocus(true);
        }
        updateImePosition();
        repaint();
        return 0;

      case WM_KILLFOCUS:
        focused_ = false;
        updateHoverUrl(-1, 0, 0);
        if (auto* t = getActiveTab(); t && t->buf) t->buf->setFocus(false);
        repaint();
        return 0;

      case WM_COMMAND:
        if (LOWORD(wp) == kIdFontSearchEdit && fontSearchHwnd_) {
          WORD code = HIWORD(wp);
          if (code == EN_CHANGE) {
            int len = GetWindowTextLengthW(fontSearchHwnd_);
            std::wstring next(static_cast<size_t>(std::max(0, len)), L'\0');
            if (len > 0) GetWindowTextW(fontSearchHwnd_, next.data(), len + 1);
            if (next != fontSearchQuery_) {
              fontSearchQuery_ = std::move(next);
              panelScrollY_ = 0.0f;
              positionFontSearchEdit();
              repaint();
            }
            return 0;
          }
          if (code == EN_SETFOCUS) {
            fontSearchFocused_ = true;
            repaint();
            return 0;
          }
          if (code == EN_KILLFOCUS) {
            fontSearchFocused_ = false;
            repaint();
            return 0;
          }
        }
        break;

      case WM_CTLCOLOREDIT:
        if (reinterpret_cast<HWND>(lp) == fontSearchHwnd_) {
          if (!fontSearchBgBrush_) updateFontSearchBrush();
          HDC hdc = reinterpret_cast<HDC>(wp);
          uint32_t cBg = 0, cFg = 0, cMuted = 0;
          TermRenderer::getPanelSearchColors(appTheme_ == "light", cBg, cFg, cMuted);
          SetTextColor(hdc, rgbToColorRef(cFg));
          SetBkColor(hdc, rgbToColorRef(cBg));
          return reinterpret_cast<LRESULT>(fontSearchBgBrush_);
        }
        if (reinterpret_cast<HWND>(lp) == editHwnd_) {
          if (!editBgBrush_) updateRenameBrush();
          HDC hdc = reinterpret_cast<HDC>(wp);
          SetTextColor(hdc, rgbToColorRef(scheme_.textPrimary));
          SetBkColor(hdc, rgbToColorRef(scheme_.stripBg));
          return reinterpret_cast<LRESULT>(editBgBrush_);
        }
        break;

      case WM_ERASEBKGND:
        return 1;

      case WM_PAINT: {
        PAINTSTRUCT ps{};
        BeginPaint(hwnd, &ps);
        RenderFrameState st;
        st.tabs.reserve(tabs_.size());
        for (const auto& t : tabs_) {
          st.tabs.push_back({t->localId, utf8ToWideStr(t->title), t->status,
                             t->localId == activeTabId_, t->localId == editingTabId_,
                             t->hasNotification});
        }
        auto* act = getActiveTab();
        st.activeBuffer = act ? act->buf.get() : nullptr;
        st.deviceName = deviceName_;
        st.routeBadge = routeBadge_;
        st.activeTabTitle = act ? utf8ToWideStr(act->title) : L"-";
        st.credLabel = utf8ToWideStr(savedUser_.empty() ? defaultUser_ : savedUser_);
        st.isDarwinHost = isDarwinHost();
        st.isLinuxHost = isLinuxHost();
        st.localMode = localMode_;
        st.tunnelConnected = tunnelConnected_;
        st.net = netState_;
        st.netProtoExpanded = netProtoExpanded_;
        st.netDraftDirty = netDraftDirty_;
        st.netDraftMode = netDraftMode_;
        st.netDraftPoolIds = netDraftPoolIds_;
        st.showReconnectBanner = pipeDisconnected_ ||
                                 (act && act->status == TabStatus::Reconnecting) ||
                                 (!tabs_.empty() && initSyncDone_ && !tunnelConnected_);
        st.reconnectShowRetry = !pipeDisconnected_ || localMode_;
        if (st.showReconnectBanner) {
          if (pipeDisconnected_) {
            if (localMode_) {
              st.reconnectText = (localBridgeRetryAtMs_ > 0)
                                     ? L"本机终端宿主通道已断开，正在自动恢复..."
                                     : L"本机终端宿主通道已断开，点击重试恢复";
            } else {
              st.reconnectText = L"与 LDQ 远程主进程的终端通道已断开，请从主界面重新打开";
            }
          } else {
            std::string err = (act && act->status == TabStatus::Reconnecting) ? act->lastError : "";
            st.reconnectText = err.empty()
                                   ? L"连接中断，后台任务仍在运行，正在重连..."
                                   : utf8ToWideStr("连接中断（" + err + "），正在重试...");
          }
        }
        st.showEmptyCard = showEmptyCard_ && tabs_.empty();
        st.emptyTitle = emptyTitle_;
        st.emptyDesc = emptyDesc_;
        st.emptyShowRetry = emptyShowRetry_;
        st.toastText = toastText_;
        st.imeCompStr = imeCompStr_;
        st.imeCursorPos = imeCursorPos_;
        st.cursorBlinkOn = cursorBlinkOn_;
        st.windowFocused = focused_;
        st.windowMaximized = IsZoomed(hwnd) != FALSE;
        st.hoveredTabIdx = hoveredTabIdx_;
        st.hoveredTabClose = hoveredTabClose_;
        st.dragTabId = tabDragging_ ? dragTabCandidateId_ : 0;
        st.dragOffsetX = tabDragging_ ? tabDragOffsetX_ : 0.0f;
        tabScrollX_ = std::clamp(tabScrollX_, 0.0f, renderer_.tabMaxScrollX() > 0.0f ? renderer_.tabMaxScrollX() : std::max(0.0f, tabScrollX_));
        st.tabScrollX = tabScrollX_;
        st.hoveredKind = hoveredKind_;
        st.hoveredData = hoveredData_;
        ensureTermTileOrderLoaded();
        st.panelOpen = panelOpen_;
        st.panelPage = panelPage_;
        st.panelScrollY = panelScrollY_;
        st.panelScrollDragging = panelScrollDragging_;
        st.pasteModalOpen = pasteModal_.open;
        st.pasteModalBreaks = pasteModal_.breaks;
        st.pasteModalLineCount = pasteModal_.lineCount;
        st.pasteModalCharCount = pasteModal_.charCount;
        st.pasteModalPreviewLines = pasteModal_.previewLines;
        st.pasteModalHiddenLines = pasteModal_.hiddenLines;
        st.termTileOrder = termTileOrder_;
        st.dragTermTileKey = termTileDragging_ ? termTilePressedKey_ : std::string{};
        st.dragTermTileOffsetX = termTileDragging_ ? termTileOffsetX_ : 0.0f;
        st.fontSearchQuery = fontSearchQuery_;
        st.fontSearchFocused = fontSearchFocused_;
        st.floatDragging = orbDragging_;
        st.floatDragX = orbDragging_ ? orbDragCurX_ : -1.0f;
        st.floatDragY = orbDragging_ ? orbDragCurY_ : -1.0f;
        st.scrollbarAlpha = scrollbarAlpha_;
        st.spinnerAngle = spinnerAngle_;
        st.hoverUrlRow = hoverUrlRow_;
        st.hoverUrlStartCol = hoverUrlStartCol_;
        st.hoverUrlEndCol = hoverUrlEndCol_;
        st.prefs = prefs_;
        st.scheme = scheme_;
        st.panelIsLight = (appTheme_ == "light");
        renderer_.render(st);
        EndPaint(hwnd, &ps);
        if (fontSearchHwnd_) positionFontSearchEdit();
        return 0;
      }

      case WM_TIMER:
        if (wp == kTimerBlink) {
          cursorBlinkOn_ = !cursorBlinkOn_;
          if (focused_ || !imeCompStr_.empty()) repaint();
        } else if (wp == kTimerAnim) {
          bool need = false;
          auto* act = getActiveTab();
          if ((!pipeDisconnected_ &&
               ((act && act->status == TabStatus::Reconnecting) || (!tabs_.empty() && initSyncDone_ && !tunnelConnected_))) ||
              (pipeDisconnected_ && localMode_ && localBridgeRetryAtMs_ > 0)) {
            spinnerAngle_ += 0.35f;
            need = true;
          }
          if (scrollbarAlpha_ > 0.0f && !scrollbarDragging_ && !scrollbarHovered_) {
            scrollbarAlpha_ = std::max(0.0f, scrollbarAlpha_ - 0.05f);
            need = true;
          }
          if (need) repaint();
        } else if (wp == kTimerBgSync) {
          if (!pipeDisconnected_ && initSyncDone_ && !IsIconic(hwnd)) requestSyncSessions(true);
        } else if (wp == kTimerReconnect) {
          if (pipeDisconnected_) {
            if (localMode_ && localBridgeRetryAtMs_ > 0 && nowMs() >= localBridgeRetryAtMs_) {
              localBridgeRetryAtMs_ = 0;
              reconnectLocalBridge();
            }
          } else {
            uint64_t now = nowMs();
            for (auto& t : tabs_) {
              if (t->status == TabStatus::Reconnecting && t->retryAtMs > 0 && now >= t->retryAtMs) {
                t->retryAtMs = 0;
                t->status = TabStatus::Connecting;
                sendOpenTab(t.get());
              }
            }
          }
        } else if (wp == kTimerToast) {
          KillTimer(hwnd, kTimerToast);
          toastText_.clear();
          repaint();
        } else if (wp == kTimerTrayCleanup) {
          removeTrayNotifyIcon();
        } else if (wp == kTimerTermTileHold) {
          KillTimer(hwnd, kTimerTermTileHold);
          if (!termTilePressedKey_.empty() && panelOpen_ && panelPage_ == PanelPage::Home &&
              termTileOrder_.size() > 1) {
            termTileDragging_ = true;
            termTileAnchorX_ = termTileLastX_;
            termTileOffsetX_ = 0.0f;
            hoveredKind_ = HitKind::None;
            repaint();
          }
        }
        return 0;

      case WM_TERM_TRAY_NOTIFY: {
        UINT ev = LOWORD(lp);
        if (ev == NIN_BALLOONUSERCLICK || ev == WM_LBUTTONUP) {
          uint32_t targetTab = trayNotifyTabId_;
          removeTrayNotifyIcon();
          bringTermWindowToFront();
          stopWindowFlash();
          if (targetTab != 0 && getTab(targetTab)) {
            activateTab(targetTab);
          }
        } else if (ev == NIN_BALLOONTIMEOUT || ev == NIN_BALLOONHIDE) {
          removeTrayNotifyIcon();
        }
        return 0;
      }

      case WM_TERM_PIPE_MSG: {
        auto frames = pipe_.takePendingFrames();
        for (const auto& f : frames) {
          handlePipeMessage(f.type, f.payload);
        }
        return 0;
      }

      case WM_TERM_PIPE_EOF:
        pipeDisconnected_ = true;
        tunnelConnected_ = false;
        routeBadge_.clear();
        termLog("[pipe] EOF reason=" + pipe_.lastFailReason() +
                " err=" + std::to_string(static_cast<unsigned long>(wp)));
        if (localMode_) {
          for (auto& t : tabs_) {
            if (!t->sessionId.empty() &&
                (t->status == TabStatus::Connected || t->status == TabStatus::Connecting)) {
              t->status = TabStatus::Reconnecting;
              t->retryAttempt = 0;
              t->retryAtMs = 0;
            }
          }
          localBridgeRetryAttempt_ = 0;
          scheduleLocalBridgeReconnect();
        } else {
          showToast(L"与主进程的终端通道已断开");
          repaint();
        }
        return 0;

      case WM_COPYDATA: {
        if (localMode_ && lp != 0) {
          auto* cds = reinterpret_cast<const COPYDATASTRUCT*>(lp);
          if (cds->dwData == kLocalFocusCopyDataTag) {
            std::string sid;
            if (cds->cbData > 0 && cds->cbData < 256 && cds->lpData != nullptr) {
              const char* p = static_cast<const char*>(cds->lpData);
              sid.assign(p, cds->cbData);
            }
            focusOrQueueSession(sid);
            return TRUE;
          }
        }
        return FALSE;
      }

      case WM_KEYUP:
      case WM_SYSKEYUP:
        if (wp == VK_CONTROL && (GetKeyState(VK_CONTROL) & 0x8000) == 0) {
          updateHoverUrl(-1, 0, 0);
        }
        break;

      case WM_KEYDOWN:
      case WM_SYSKEYDOWN:
        suppressNextChar_ = handleKeyDown(wp);
        if (suppressNextChar_) return 0;
        if (msg == WM_SYSKEYDOWN) {
          // Keep system window shortcuts (Alt+F4, Alt+Space) and AltGr (Ctrl+Alt) intact.
          if (wp == VK_F4 || wp == VK_SPACE) break;
          if (pasteModal_.open) {
            suppressNextChar_ = true;
            return 0;
          }
          if (!imeCompStr_.empty()) break;
          bool ctrlHeld = (GetKeyState(VK_CONTROL) & 0x8000) != 0;
          if (ctrlHeld) break;
          if (auto* t = getActiveTab(); t && t->status == TabStatus::Connected && t->buf) {
            BYTE kb[256] = {};
            if (GetKeyboardState(kb)) {
              // Strip Alt/Ctrl bits so ToUnicode resolves shifted/OEM keys (e.g. Alt+., Alt+/, Alt+Shift+B).
              kb[VK_MENU] = kb[VK_LMENU] = kb[VK_RMENU] = 0;
              kb[VK_CONTROL] = kb[VK_LCONTROL] = kb[VK_RCONTROL] = 0;
              wchar_t uni[4] = {};
              UINT sc = (static_cast<UINT>(lp) >> 16) & 0xFFu;
              int rc = ToUnicode(static_cast<UINT>(wp), sc, kb, uni, 4, 0);
              if (rc == 1 && uni[0] >= 0x20 && uni[0] <= 0x7E) {
                t->buf->clearGhostSuggestion();
                resetCursorBlink();
                t->buf->scrollToBottom();
                if (t->buf->win32InputMode()) {
                  t->buf->sendUnichar(static_cast<uint32_t>(uni[0]), currentVTermMod() | VTERM_MOD_ALT);
                } else {
                  char seq[2] = {0x1B, static_cast<char>(uni[0])};
                  pipe_.sendTabInput(t->localId, seq, 2);
                }
                suppressNextChar_ = true;
                return 0;
              }
            }
          }
        }
        break;

      case WM_SYSCHAR:
        if (suppressNextChar_) {
          suppressNextChar_ = false;
          return 0;
        }
        break;

      case WM_CHAR: {
        if (suppressNextChar_) {
          suppressNextChar_ = false;
          return 0;
        }
        if (pasteModal_.open) return 0;
        auto* t = getActiveTab();
        if (!t || t->status != TabStatus::Connected || !t->buf) return 0;
        wchar_t wc = static_cast<wchar_t>(wp);
        if (wc < 0x20 && wc != '\t' && wc != '\r') return 0;
        if (wc >= 0xD800 && wc <= 0xDBFF) {
          highSurrogate_ = wc;
          return 0;
        }
        uint32_t cp = wc;
        if (wc >= 0xDC00 && wc <= 0xDFFF && highSurrogate_ != 0) {
          cp = 0x10000u + (((static_cast<uint32_t>(highSurrogate_) - 0xD800u) << 10) |
                           (static_cast<uint32_t>(wc) - 0xDC00u));
          highSurrogate_ = 0;
        } else {
          highSurrogate_ = 0;
        }
        if (wc == '\r') {
          t->buf->clearGhostSuggestion();
          resetCursorBlink();
          t->buf->scrollToBottom();
          pipe_.sendTabInput(t->localId, "\r", 1);
        } else if (wc == '\t') {
          t->buf->clearGhostSuggestion();
          resetCursorBlink();
          t->buf->scrollToBottom();
          pipe_.sendTabInput(t->localId, "\t", 1);
        } else {
          if (prefs_.inlineSuggestEnabled) {
            t->buf->onLocalTypedChar(cp);
          }
          resetCursorBlink();
          std::string utf8;
          ldq::json::appendUtf8(utf8, cp);
          t->buf->scrollToBottom();
          pipe_.sendTabInput(t->localId, utf8.data(), utf8.size());
          repaint();
        }
        return 0;
      }

      case WM_SETCURSOR:
        if (LOWORD(lp) == HTCLIENT) {
          POINT pt{};
          GetCursorPos(&pt);
          ScreenToClient(hwnd, &pt);
          float s = renderer_.dpiScale();
          float dx = pt.x / s, dy = pt.y / s;
          HitRegion hr = renderer_.hitTest(dx, dy);
          LPCWSTR cur = IDC_ARROW;
          if (pasteModal_.open) {
            if (hr.kind == HitKind::PasteModalCancel || hr.kind == HitKind::PasteModalRaw ||
                hr.kind == HitKind::PasteModalSingleLine) {
              cur = IDC_HAND;
            }
          } else if (hr.kind == HitKind::FontSearchBox) {
            cur = IDC_IBEAM;
          } else if (hr.kind == HitKind::FloatOrb || hr.kind == HitKind::RetryBtn ||
                     (panelOpen_ && hr.kind != HitKind::None && hr.kind != HitKind::PanelBackdrop &&
                      hr.kind != HitKind::PanelSurface && hr.kind != HitKind::PanelScrollbar &&
                      hr.kind != HitKind::DragTitlebar)) {
            cur = IDC_HAND;
          } else if (!panelOpen_ && dy >= TermRenderer::kTitlebarDip && hr.kind == HitKind::None) {
            auto* t = getActiveTab();
            int r = 0, c = 0;
            bool ctrlUrl = false;
            if ((GetKeyState(VK_CONTROL) & 0x8000) && t && t->buf && renderer_.pointToCell(dx, dy, r, c)) {
              ctrlUrl = !t->buf->urlAtViewportCell(r, c).empty();
            }
            if (ctrlUrl) cur = IDC_HAND;
            else if (t && t->buf && (t->buf->mouseMode() == VTERM_PROP_MOUSE_NONE || (GetKeyState(VK_SHIFT) & 0x8000))) {
              cur = IDC_IBEAM;
            }
          }
          SetCursor(LoadCursorW(nullptr, cur));
          return TRUE;
        }
        break;

      case WM_IME_SETCONTEXT:
        // Hide system floating composition box; we render inline composition with dashed underline.
        return DefWindowProcW(hwnd, msg, wp, lp & ~static_cast<LPARAM>(ISC_SHOWUICOMPOSITIONWINDOW));

      case WM_IME_STARTCOMPOSITION:
        updateImePosition();
        return 0;

      case WM_IME_COMPOSITION: {
        HIMC himc = ImmGetContext(hwnd);
        if (himc) {
          if (lp & GCS_RESULTSTR) {
            LONG bytes = ImmGetCompositionStringW(himc, GCS_RESULTSTR, nullptr, 0);
            if (bytes > 0 && !pasteModal_.open) {
              std::wstring res(static_cast<size_t>(bytes / sizeof(wchar_t)), L'\0');
              ImmGetCompositionStringW(himc, GCS_RESULTSTR, res.data(), static_cast<DWORD>(bytes));
              if (auto* t = getActiveTab(); t && t->status == TabStatus::Connected && t->buf) {
                std::string utf8 = wideToUtf8(res);
                t->buf->scrollToBottom();
                pipe_.sendTabInput(t->localId, utf8.data(), utf8.size());
              }
            }
            imeCompStr_.clear();
          }
          if (lp & GCS_COMPSTR) {
            LONG bytes = ImmGetCompositionStringW(himc, GCS_COMPSTR, nullptr, 0);
            if (bytes > 0) {
              imeCompStr_.resize(static_cast<size_t>(bytes / sizeof(wchar_t)));
              ImmGetCompositionStringW(himc, GCS_COMPSTR, imeCompStr_.data(), static_cast<DWORD>(bytes));
            } else {
              imeCompStr_.clear();
            }
            imeCursorPos_ = static_cast<int>(ImmGetCompositionStringW(himc, GCS_CURSORPOS, nullptr, 0));
          }
          ImmReleaseContext(hwnd, himc);
          updateImePosition();
          repaint();
        }
        if (lp & GCS_RESULTSTR) return 0;
        break;
      }

      case WM_IME_ENDCOMPOSITION:
        imeCompStr_.clear();
        repaint();
        return 0;

      case WM_MOUSEMOVE: {
        float s = renderer_.dpiScale();
        float dx = GET_X_LPARAM(lp) / s;
        float dy = GET_Y_LPARAM(lp) / s;
        if (!mouseTracking_) {
          TRACKMOUSEEVENT tme{sizeof(tme), TME_LEAVE, hwnd, 0};
          TrackMouseEvent(&tme);
          mouseTracking_ = true;
        }
        if (dragTabCandidateId_ != 0) {
          if (!tabDragging_ && std::abs(dx - tabDragStartX_) >= 6.0f && tabs_.size() > 1) {
            tabDragging_ = true;
            tabReordered_ = false;
          }
          if (tabDragging_) {
            size_t idx = tabs_.size();
            for (size_t i = 0; i < tabs_.size(); ++i) {
              if (tabs_[i]->localId == dragTabCandidateId_) { idx = i; break; }
            }
            if (idx < tabs_.size() && tabDragTabW_ > 1.0f) {
              float delta = dx - tabDragAnchorX_;
              if (idx > 0 && delta < -tabDragTabW_ * 0.5f) {
                std::swap(tabs_[idx], tabs_[idx - 1]);
                tabDragAnchorX_ -= tabDragTabW_;
                delta += tabDragTabW_;
                tabReordered_ = true;
              } else if (idx + 1 < tabs_.size() && delta > tabDragTabW_ * 0.5f) {
                std::swap(tabs_[idx], tabs_[idx + 1]);
                tabDragAnchorX_ += tabDragTabW_;
                delta -= tabDragTabW_;
                tabReordered_ = true;
              }
              tabDragOffsetX_ = std::clamp(delta, -tabDragTabW_, tabDragTabW_);
              repaint();
            }
          }
          return 0;
        }
        if (orbPressed_) {
          float dist = std::hypot(dx - orbDownX_, dy - orbDownY_);
          if (!orbDragging_ && dist >= 5.0f) orbDragging_ = true;
          if (orbDragging_) {
            orbDragCurX_ = std::clamp(orbOrigX_ + (dx - orbDownX_), TermRenderer::kFloatMarginDip,
                                      renderer_.viewWidthDip() - TermRenderer::kFloatOrbSizeDip - TermRenderer::kFloatMarginDip);
            orbDragCurY_ = std::clamp(orbOrigY_ + (dy - orbDownY_), TermRenderer::kTitlebarDip + TermRenderer::kFloatMarginDip,
                                      renderer_.viewHeightDip() - TermRenderer::kFloatOrbSizeDip - TermRenderer::kFloatMarginDip);
            repaint();
          }
          return 0;
        }
        if (panelOpen_ && !termTilePressedKey_.empty()) {
          termTileLastX_ = dx;
          if (!termTileDragging_) {
            if (std::hypot(dx - termTileDownX_, dy - termTileDownY_) >= 5.0f) {
              KillTimer(hwnd, kTimerTermTileHold);
            }
          } else {
            auto it = std::find(termTileOrder_.begin(), termTileOrder_.end(), termTilePressedKey_);
            if (it != termTileOrder_.end()) {
              int curIdx = static_cast<int>(std::distance(termTileOrder_.begin(), it));
              float delta = dx - termTileAnchorX_;
              int targetIdx = computeTermTileSwapTargetIndex(
                  curIdx, termTileWidthDip_, 8.0f, delta, static_cast<int>(termTileOrder_.size()));
              if (targetIdx != curIdx && targetIdx >= 0 &&
                  static_cast<size_t>(targetIdx) < termTileOrder_.size()) {
                const std::string targetKey = termTileOrder_[static_cast<size_t>(targetIdx)];
                termTileOrder_ = reorderTermTileOrder(termTileOrder_, termTilePressedKey_, targetKey);
                termTileAnchorX_ += static_cast<float>(targetIdx - curIdx) * (termTileWidthDip_ + 8.0f);
                delta = dx - termTileAnchorX_;
              }
              termTileOffsetX_ = delta;
              repaint();
            }
          }
          return 0;
        }
        if (sliderDragging_) {
          updateSliderFromX(dx);
          return 0;
        }
        if (panelScrollDragging_) {
          float maxScroll = renderer_.panelMaxScrollY();
          const auto& tr = renderer_.panelScrollTrackRect();
          const auto& th = renderer_.panelScrollThumbRect();
          float thumbH = th.bottom - th.top;
          float maxTravel = std::max(1.0f, (tr.bottom - tr.top) - thumbH);
          if (maxScroll > 0.5f && tr.bottom > tr.top) {
            float nextThumbTop = std::clamp(dy - panelScrollDragOffsetY_, tr.top, tr.bottom - thumbH);
            panelScrollY_ = std::clamp(((nextThumbTop - tr.top) / maxTravel) * maxScroll, 0.0f, maxScroll);
            repaint();
          }
          return 0;
        }
        if (scrollbarDragging_) {
          auto* t = getActiveTab();
          const auto& sr = renderer_.scrollbarRect();
          if (t && t->buf && sr.bottom > sr.top) {
            float frac = std::clamp((dy - sr.top) / (sr.bottom - sr.top), 0.0f, 1.0f);
            t->buf->scrollToOffset(static_cast<int>(std::lround((1.0f - frac) * t->buf->scrollbackSize())));
            scrollbarAlpha_ = 1.0f;
            repaint();
          }
          return 0;
        }
        if (selecting_) {
          auto* t = getActiveTab();
          int r = 0;
          float fc = 0.0f;
          if (t && t->buf && renderer_.pointToFracCell(dx, dy, r, fc, true)) {
            int absLine = t->buf->viewportRowToAbsLine(r);
            if (selectMode_ == SelectMode::Word) {
              int c = std::clamp(static_cast<int>(std::floor(fc)), 0, t->buf->cols() - 1);
              TermPos curStart{}, curEnd{};
              if (t->buf->getWordRangeAt({absLine, c}, curStart, curEnd)) {
                TermPos a = (curStart < selOriginStart_) ? curStart : selOriginStart_;
                TermPos b = (selOriginEnd_ < curEnd) ? curEnd : selOriginEnd_;
                t->buf->setSelectionRange(a, b);
              }
            } else if (selectMode_ == SelectMode::Line) {
              TermPos curStart{}, curEnd{};
              if (t->buf->getLogicalLineRangeAt(absLine, curStart, curEnd)) {
                TermPos a = (curStart < selOriginStart_) ? curStart : selOriginStart_;
                TermPos b = (selOriginEnd_ < curEnd) ? curEnd : selOriginEnd_;
                t->buf->setSelectionRange(a, b);
              }
            } else {
              t->buf->updateSelection({absLine, t->buf->snapSelectionBoundary(absLine, fc)});
            }
            repaint();
          }
          return 0;
        }

        HitRegion hr = renderer_.hitTest(dx, dy);
        HitKind prevKind = hoveredKind_;
        std::string prevData = hoveredData_;
        int prevTab = hoveredTabIdx_;
        bool prevClose = hoveredTabClose_;
        hoveredKind_ = hr.kind;
        hoveredData_ = hr.data;
        hoveredTabIdx_ = -1;
        hoveredTabClose_ = false;
        if (hr.kind == HitKind::TabItem || hr.kind == HitKind::TabClose) {
          for (size_t i = 0; i < tabs_.size(); ++i) {
            if (tabs_[i]->localId == hr.tabId) {
              hoveredTabIdx_ = static_cast<int>(i);
              hoveredTabClose_ = (hr.kind == HitKind::TabClose);
              break;
            }
          }
        }
        scrollbarHovered_ = (!pasteModal_.open && dx >= renderer_.viewWidthDip() - 16.0f && dy >= TermRenderer::kTitlebarDip);
        if (scrollbarHovered_) scrollbarAlpha_ = 1.0f;

        if (auto* t = getActiveTab(); t && t->buf && !panelOpen_ && !pasteModal_.open && dy >= TermRenderer::kTitlebarDip && hr.kind == HitKind::None &&
            (GetKeyState(VK_CONTROL) & 0x8000)) {
          int ur = 0, uc = 0, usc = 0, uec = 0;
          std::string url;
          if (renderer_.pointToCell(dx, dy, ur, uc) && t->buf->urlSpanAtViewportCell(ur, uc, url, usc, uec)) {
            updateHoverUrl(ur, usc, uec);
          } else {
            updateHoverUrl(-1, 0, 0);
          }
        } else {
          updateHoverUrl(-1, 0, 0);
        }
        if (auto* t = getActiveTab(); t && t->buf && !panelOpen_ && !pasteModal_.open && t->buf->mouseMode() != VTERM_PROP_MOUSE_NONE &&
            !(GetKeyState(VK_SHIFT) & 0x8000)) {
          int r = 0, c = 0;
          if (renderer_.pointToCell(dx, dy, r, c)) {
            t->buf->sendMouseMove(r, c, currentVTermMod());
          }
        }
        if (prevKind != hoveredKind_ || prevData != hoveredData_ || prevTab != hoveredTabIdx_ || prevClose != hoveredTabClose_ || scrollbarHovered_) {
          repaint();
        }
        return 0;
      }

      case WM_MOUSELEAVE:
        mouseTracking_ = false;
        hoveredKind_ = HitKind::None;
        hoveredData_.clear();
        hoveredTabIdx_ = -1;
        hoveredTabClose_ = false;
        scrollbarHovered_ = false;
        updateHoverUrl(-1, 0, 0);
        repaint();
        return 0;

      case WM_LBUTTONDOWN: {
        float s = renderer_.dpiScale();
        float dx = GET_X_LPARAM(lp) / s;
        float dy = GET_Y_LPARAM(lp) / s;
        HitRegion hr = renderer_.hitTest(dx, dy);
        bool keepSearchFocus = panelOpen_ && (hr.kind == HitKind::FontSearchBox ||
                                              hr.kind == HitKind::FontSearchClear ||
                                              hr.kind == HitKind::PanelSurface ||
                                              hr.kind == HitKind::PanelScrollbar);
        if (!keepSearchFocus) {
          SetFocus(hwnd);
        }

        if (hr.kind == HitKind::CaptionMin || hr.kind == HitKind::CaptionMax || hr.kind == HitKind::CaptionClose) {
          pressedTitleBtnKind_ = hr.kind;
          pressedTabCloseId_ = 0;
          SetCapture(hwnd);
          return 0;
        }
        if (pasteModal_.open) {
          if (hr.kind == HitKind::PasteModalSingleLine) {
            resolvePasteConfirmModal(1);
          } else if (hr.kind == HitKind::PasteModalRaw) {
            resolvePasteConfirmModal(2);
          } else if (hr.kind == HitKind::PasteModalCancel || hr.kind == HitKind::PasteModalBackdrop) {
            resolvePasteConfirmModal(0);
          } else if (hr.kind == HitKind::PasteModalSurface) {
            return 0;
          } else {
            resolvePasteConfirmModal(0);
          }
          return 0;
        }
        if (hr.kind == HitKind::FloatOrb) {
          auto r = renderer_.floatOrbRect(prefs_);
          orbPressed_ = true;
          orbDragging_ = false;
          orbDownX_ = dx;
          orbDownY_ = dy;
          orbOrigX_ = r.left;
          orbOrigY_ = r.top;
          orbDragCurX_ = r.left;
          orbDragCurY_ = r.top;
          SetCapture(hwnd);
          return 0;
        }
        if (hr.kind == HitKind::TabScrollLeft) { scrollTabStripBy(-renderer_.tabScrollStepX()); return 0; }
        if (hr.kind == HitKind::TabScrollRight) { scrollTabStripBy(renderer_.tabScrollStepX()); return 0; }
        if (hr.kind == HitKind::TabClose) {
          pressedTitleBtnKind_ = hr.kind;
          pressedTabCloseId_ = hr.tabId;
          SetCapture(hwnd);
          return 0;
        }
        if (hr.kind == HitKind::TabItem) {
          activateTab(hr.tabId);
          if (editingTabId_ == 0 && tabs_.size() > 1) {
            dragTabCandidateId_ = hr.tabId;
            tabDragging_ = false;
            tabReordered_ = false;
            tabDragStartX_ = dx;
            tabDragAnchorX_ = dx;
            tabDragOffsetX_ = 0.0f;
            tabDragTabW_ = std::max(1.0f, hr.rect.right - hr.rect.left);
            SetCapture(hwnd);
          }
          return 0;
        }
        if (hr.kind == HitKind::NewTabBtn) {
          std::string sh = shells_.empty() ? "" : shells_[0].id;
          std::string lb = defaultShellLabel();
          bool defElev = defaultNewTabElevated();
          createTab("create", "", sh, defElev, formatDefaultTitle(lb, defElev), false, true, TabStatus::Connecting);
          return 0;
        }
        if (hr.kind == HitKind::MenuDropBtn) { showShellMenu(hr.rect.left, hr.rect.bottom + 2.0f); return 0; }
        if (hr.kind == HitKind::RetryBtn) { retryNow(); return 0; }
        if (hr.kind == HitKind::ScrollbarTrack) {
          scrollbarDragging_ = true;
          SetCapture(hwnd);
          return 0;
        }
        if (panelOpen_) {
          if (hr.kind == HitKind::PanelScrollbar) {
            float maxScroll = renderer_.panelMaxScrollY();
            if (maxScroll > 0.5f) {
              const auto& tr = renderer_.panelScrollTrackRect();
              const auto& th = renderer_.panelScrollThumbRect();
              float thumbH = th.bottom - th.top;
              float maxTravel = std::max(1.0f, (tr.bottom - tr.top) - thumbH);
              if (dy >= th.top && dy <= th.bottom) {
                panelScrollDragOffsetY_ = dy - th.top;
              } else {
                panelScrollDragOffsetY_ = thumbH * 0.5f;
                float nextThumbTop = std::clamp(dy - panelScrollDragOffsetY_, tr.top, tr.bottom - thumbH);
                panelScrollY_ = std::clamp(((nextThumbTop - tr.top) / maxTravel) * maxScroll, 0.0f, maxScroll);
              }
              panelScrollDragging_ = true;
              SetCapture(hwnd);
              repaint();
            }
            return 0;
          }
          if (panelPage_ == PanelPage::Home) {
            const std::string tileKey = termTileKeyForHit(hr.kind);
            if (!tileKey.empty()) {
              ensureTermTileOrderLoaded();
              termTilePressedKey_ = tileKey;
              termTileStartOrder_ = termTileOrder_;
              termTileDownX_ = dx;
              termTileDownY_ = dy;
              termTileLastX_ = dx;
              termTileAnchorX_ = dx;
              termTileOffsetX_ = 0.0f;
              termTileWidthDip_ = std::max(1.0f, hr.rect.right - hr.rect.left);
              termTileDragging_ = false;
              SetCapture(hwnd);
              if (termTileOrder_.size() > 1) {
                SetTimer(hwnd, kTimerTermTileHold, 300, nullptr);
              }
              return 0;
            }
          }
          handlePanelHit(hr);
          if (sliderDragging_) updateSliderFromX(dx);
          return 0;
        }

        auto* t = getActiveTab();
        int r = 0, c = 0;
        if (t && t->buf && renderer_.pointToCell(dx, dy, r, c)) {
          claimActiveTabSize(false);
          if ((GetKeyState(VK_CONTROL) & 0x8000) != 0) {
            std::string url = t->buf->urlAtViewportCell(r, c);
            if (!url.empty()) {
              openTerminalUrl(url);
              return 0;
            }
          }
          bool shiftHeld = (GetKeyState(VK_SHIFT) & 0x8000) != 0;
          if (!shiftHeld && t->buf->mouseMode() != VTERM_PROP_MOUSE_NONE) {
            t->buf->sendMouseMove(r, c, currentVTermMod());
            t->buf->sendMouseButton(1, true, currentVTermMod());
            mouseReportedDown_ = true;
            SetCapture(hwnd);
          } else {
            int px = GET_X_LPARAM(lp);
            int py = GET_Y_LPARAM(lp);
            uint64_t now = nowMs();
            int maxDx = std::max(4, GetSystemMetrics(SM_CXDOUBLECLK) / 2);
            int maxDy = std::max(4, GetSystemMetrics(SM_CYDOUBLECLK) / 2);
            bool isTriple = lastDblClickMs_ > 0 && (now - lastDblClickMs_ <= GetDoubleClickTime()) &&
                            std::abs(px - lastDblClickX_) <= maxDx && std::abs(py - lastDblClickY_) <= maxDy;
            if (isTriple) {
              lastDblClickMs_ = 0;
              int absLine = t->buf->viewportRowToAbsLine(r);
              if (t->buf->getLogicalLineRangeAt(absLine, selOriginStart_, selOriginEnd_)) {
                t->buf->setSelectionRange(selOriginStart_, selOriginEnd_);
                selectMode_ = SelectMode::Line;
                selecting_ = true;
                SetCapture(hwnd);
              }
            } else {
              float fc = 0.0f;
              int fr = r;
              renderer_.pointToFracCell(dx, dy, fr, fc, true);
              int absLine = t->buf->viewportRowToAbsLine(fr);
              t->buf->startSelection({absLine, t->buf->snapSelectionBoundary(absLine, fc)});
              selectMode_ = SelectMode::Char;
              selecting_ = true;
              SetCapture(hwnd);
            }
            repaint();
          }
        }
        return 0;
      }

      case WM_LBUTTONUP: {
        float s = renderer_.dpiScale();
        float dx = GET_X_LPARAM(lp) / s;
        float dy = GET_Y_LPARAM(lp) / s;
        if (pressedTitleBtnKind_ != HitKind::None) {
          HitKind pk = pressedTitleBtnKind_;
          uint32_t tabId = pressedTabCloseId_;
          pressedTitleBtnKind_ = HitKind::None;
          pressedTabCloseId_ = 0;
          ReleaseCapture();
          HitRegion hr = renderer_.hitTest(dx, dy);
          if (pk == HitKind::CaptionMin && hr.kind == HitKind::CaptionMin) {
            ShowWindow(hwnd, SW_MINIMIZE);
          } else if (pk == HitKind::CaptionMax && hr.kind == HitKind::CaptionMax) {
            ShowWindow(hwnd, IsZoomed(hwnd) ? SW_RESTORE : SW_MAXIMIZE);
          } else if (pk == HitKind::CaptionClose && hr.kind == HitKind::CaptionClose) {
            PostMessageW(hwnd, WM_CLOSE, 0, 0);
          } else if (pk == HitKind::TabClose && hr.kind == HitKind::TabClose && hr.tabId == tabId) {
            closeAndKillTab(tabId);
          }
          return 0;
        }
        if (dragTabCandidateId_ != 0) {
          bool didReorder = tabDragging_ && tabReordered_;
          dragTabCandidateId_ = 0;
          tabDragging_ = false;
          tabReordered_ = false;
          tabDragOffsetX_ = 0.0f;
          ReleaseCapture();
          if (didReorder) {
            sendTabReorder();
          }
          repaint();
          return 0;
        }
        if (orbPressed_) {
          bool dragged = orbDragging_;
          orbPressed_ = false;
          orbDragging_ = false;
          ReleaseCapture();
          if (!dragged) {
            if (panelOpen_) {
              closePanel();
            } else {
              panelOpen_ = true;
              panelPage_ = PanelPage::Home;
              panelScrollY_ = 0.0f;
            }
          } else {
            float minY = TermRenderer::kTitlebarDip + TermRenderer::kFloatMarginDip;
            float maxY = std::max(minY, renderer_.viewHeightDip() - TermRenderer::kFloatOrbSizeDip - TermRenderer::kFloatMarginDip);
            prefs_.floatOnLeft = (orbDragCurX_ + TermRenderer::kFloatOrbSizeDip * 0.5f) < (renderer_.viewWidthDip() * 0.5f);
            prefs_.floatYFraction = maxY > minY ? std::clamp((orbDragCurY_ - minY) / (maxY - minY), 0.0f, 1.0f) : 0.38f;
            savePrefs(prefs_);
          }
          repaint();
          return 0;
        }
        if (!termTilePressedKey_.empty()) {
          KillTimer(hwnd, kTimerTermTileHold);
          const bool wasDragging = termTileDragging_;
          const std::string pressedKey = termTilePressedKey_;
          const bool changed = wasDragging && (termTileOrder_ != termTileStartOrder_);
          termTileDragging_ = false;
          termTilePressedKey_.clear();
          termTileStartOrder_.clear();
          termTileOffsetX_ = 0.0f;
          ReleaseCapture();
          if (wasDragging) {
            if (changed) {
              saveTermTileOrderRaw(termTileOrderPathFromPrefsPath(getPrefsPath()), formatTermTileOrder(termTileOrder_));
            }
            repaint();
          } else {
            HitRegion hr = renderer_.hitTest(dx, dy);
            if (termTileKeyForHit(hr.kind) == pressedKey) {
              handlePanelHit(hr);
            }
          }
          return 0;
        }
        if (sliderDragging_) {
          sliderDragging_ = false;
          ReleaseCapture();
          return 0;
        }
        if (panelScrollDragging_) {
          panelScrollDragging_ = false;
          ReleaseCapture();
          repaint();
          return 0;
        }
        if (scrollbarDragging_) {
          scrollbarDragging_ = false;
          ReleaseCapture();
          return 0;
        }
        if (mouseReportedDown_) {
          mouseReportedDown_ = false;
          ReleaseCapture();
          if (auto* t = getActiveTab(); t && t->buf) {
            int r = 0, c = 0;
            if (renderer_.pointToCell(dx, dy, r, c)) t->buf->sendMouseMove(r, c, currentVTermMod());
            t->buf->sendMouseButton(1, false, currentVTermMod());
          }
          return 0;
        }
        if (selecting_) {
          selecting_ = false;
          selectMode_ = SelectMode::None;
          ReleaseCapture();
          if (auto* t = getActiveTab(); t && t->buf && prefs_.autoCopySelection && t->buf->hasSelection()) {
            setClipboardUtf8(hwnd, t->buf->getSelectedTextUtf8());
            showToast(L"已自动复制选中文本");
          }
          repaint();
          return 0;
        }
        return 0;
      }

      case WM_LBUTTONDBLCLK: {
        SetFocus(hwnd);
        if (pasteModal_.open) return 0;
        int px = GET_X_LPARAM(lp);
        int py = GET_Y_LPARAM(lp);
        float s = renderer_.dpiScale();
        float dx = px / s;
        float dy = py / s;
        HitRegion hr = renderer_.hitTest(dx, dy);
        if (hr.kind == HitKind::TabItem) {
          dragTabCandidateId_ = 0;
          tabDragging_ = false;
          tabReordered_ = false;
          tabDragOffsetX_ = 0.0f;
          ReleaseCapture();
          beginRenameTab(hr.tabId);
          return 0;
        }
        if (hr.kind != HitKind::None || panelOpen_) {
          return wndProc(hwnd, WM_LBUTTONDOWN, wp, lp);
        }
        auto* t = getActiveTab();
        int r = 0, c = 0;
        if (t && t->buf && renderer_.pointToCell(dx, dy, r, c)) {
          bool shiftHeld = (GetKeyState(VK_SHIFT) & 0x8000) != 0;
          if (!shiftHeld && t->buf->mouseMode() != VTERM_PROP_MOUSE_NONE) {
            return wndProc(hwnd, WM_LBUTTONDOWN, wp, lp);
          }
          int absLine = t->buf->viewportRowToAbsLine(r);
          if (t->buf->getWordRangeAt({absLine, c}, selOriginStart_, selOriginEnd_)) {
            t->buf->setSelectionRange(selOriginStart_, selOriginEnd_);
            selectMode_ = SelectMode::Word;
            selecting_ = true;
            lastDblClickMs_ = nowMs();
            lastDblClickX_ = px;
            lastDblClickY_ = py;
            SetCapture(hwnd);
            repaint();
          }
        }
        return 0;
      }

      case WM_DROPFILES: {
        HDROP hDrop = reinterpret_cast<HDROP>(wp);
        auto files = collectDropFiles(hDrop, localMode_);
        DragFinish(hDrop);
        if (!files.empty()) {
          SetForegroundWindow(hwnd);
          SetFocus(hwnd);
          if (auto* t = getActiveTab(); t && t->status == TabStatus::Connected) {
            triggerStagePasteFiles(t, files, areAllImagePaths(files) ? "image" : "file", false);
          } else {
            showToast(L"当前终端尚未连接");
          }
        }
        return 0;
      }

      case WM_RBUTTONUP: {
        if (pasteModal_.open) return 0;
        auto* t = getActiveTab();
        if (!t || !t->buf) return 0;
        float s = renderer_.dpiScale();
        int r = 0, c = 0;
        if (!renderer_.pointToCell(GET_X_LPARAM(lp) / s, GET_Y_LPARAM(lp) / s, r, c)) return 0;
        if (!(GetKeyState(VK_SHIFT) & 0x8000) && t->buf->mouseMode() != VTERM_PROP_MOUSE_NONE) {
          t->buf->sendMouseMove(r, c, currentVTermMod());
          t->buf->sendMouseButton(3, true, currentVTermMod());
          t->buf->sendMouseButton(3, false, currentVTermMod());
          return 0;
        }
        if (t->buf->hasSelection()) {
          setClipboardUtf8(hwnd, t->buf->getSelectedTextUtf8());
          t->buf->clearSelection();
          showToast(L"已复制到剪贴板");
          repaint();
        } else if (t->status == TabStatus::Connected) {
          handlePasteIntoTab(t, false);
        }
        return 0;
      }

      case WM_MBUTTONUP: {
        if (pasteModal_.open) return 0;
        float s = renderer_.dpiScale();
        HitRegion hr = renderer_.hitTest(GET_X_LPARAM(lp) / s, GET_Y_LPARAM(lp) / s);
        if (hr.kind == HitKind::TabItem) {
          closeAndKillTab(hr.tabId);
          return 0;
        }
        return 0;
      }

      case WM_MOUSEWHEEL: {
        if (pasteModal_.open) return 0;
        int delta = GET_WHEEL_DELTA_WPARAM(wp);
        POINT pt{GET_X_LPARAM(lp), GET_Y_LPARAM(lp)};
        ScreenToClient(hwnd, &pt);
        float dy = pt.y / renderer_.dpiScale();
        if (!panelOpen_ && dy >= 0.0f && dy <= TermRenderer::kTitlebarDip && renderer_.tabMaxScrollX() > 0.5f) {
          float step = (delta > 0 ? -72.0f : 72.0f);
          scrollTabStripBy(step);
          return 0;
        }
        if (panelOpen_) {
          float maxScroll = renderer_.panelMaxScrollY();
          if (maxScroll > 0.5f) {
            float step = (delta > 0 ? -54.0f : 54.0f);
            panelScrollY_ = std::clamp(panelScrollY_ + step, 0.0f, maxScroll);
            repaint();
          }
          return 0;
        }
        auto* t = getActiveTab();
        if (!t || !t->buf) return 0;
        claimActiveTabSize(false);
        uint64_t now = nowMs();
        if ((now - lastWheelMs_) > 300 || (wheelAccum_ != 0 && ((delta > 0) != (wheelAccum_ > 0)))) {
          wheelAccum_ = 0;
        }
        lastWheelMs_ = now;
        wheelAccum_ += delta;
        int steps = wheelAccum_ / WHEEL_DELTA;
        if (steps == 0) return 0;
        wheelAccum_ %= WHEEL_DELTA;
        if (!(GetKeyState(VK_SHIFT) & 0x8000) && t->buf->mouseMode() != VTERM_PROP_MOUSE_NONE) {
          float dx = pt.x / renderer_.dpiScale();
          int r = 0, c = 0;
          if (renderer_.pointToCell(dx, dy, r, c)) {
            t->buf->sendMouseMove(r, c, currentVTermMod());
          }
          int btn = steps > 0 ? 4 : 5;
          int count = std::min(std::abs(steps), 10);
          int mod = currentVTermMod();
          for (int i = 0; i < count; ++i) {
            t->buf->sendMouseButton(btn, true, mod);
          }
          return 0;
        }
        if (!(GetKeyState(VK_SHIFT) & 0x8000) && t->buf->altScreen()) {
          if (!t->buf->framedMode() && t->status == TabStatus::Connected) {
            int key = steps > 0 ? VTERM_KEY_UP : VTERM_KEY_DOWN;
            int count = std::min(std::abs(steps) * 3, 10);
            for (int i = 0; i < count; ++i) {
              t->buf->sendKey(key, VTERM_MOD_NONE);
            }
          }
          return 0;
        }
        t->buf->scrollBy(steps * 3);
        scrollbarAlpha_ = 1.0f;
        repaint();
        return 0;
      }

      case WM_MOUSEHWHEEL: {
        int delta = GET_WHEEL_DELTA_WPARAM(wp);
        POINT pt{GET_X_LPARAM(lp), GET_Y_LPARAM(lp)};
        ScreenToClient(hwnd, &pt);
        float dy = pt.y / renderer_.dpiScale();
        if (!panelOpen_ && dy >= 0.0f && dy <= TermRenderer::kTitlebarDip && renderer_.tabMaxScrollX() > 0.5f) {
          float step = (delta > 0 ? 72.0f : -72.0f);
          scrollTabStripBy(step);
          return 0;
        }
        return 0;
      }

      case WM_CLOSE:
        saveWindowSize();
        DestroyWindow(hwnd);
        return 0;

      case WM_DESTROY:
        saveWindowSize();
        if (editHwnd_) {
          HWND ed = editHwnd_;
          editHwnd_ = nullptr;
          editingTabId_ = 0;
          origEditProc_ = nullptr;
          DestroyWindow(ed);
        }
        if (editFont_) { DeleteObject(editFont_); editFont_ = nullptr; }
        if (editBgBrush_) { DeleteObject(editBgBrush_); editBgBrush_ = nullptr; }
        if (localMode_) RemovePropW(hwnd, kLocalWindowPropName);
        destroyFontSearchEdit();
        KillTimer(hwnd, kTimerBlink);
        KillTimer(hwnd, kTimerAnim);
        KillTimer(hwnd, kTimerBgSync);
        KillTimer(hwnd, kTimerReconnect);
        KillTimer(hwnd, kTimerToast);
        KillTimer(hwnd, kTimerTermTileHold);
        KillTimer(hwnd, kTimerTrayCleanup);
        stopWindowFlash();
        removeTrayNotifyIcon();
        for (const auto& t : tabs_) {
          if (t->status == TabStatus::Connected) pipe_.sendTabDetach(t->localId);
        }
        PostQuitMessage(0);
        return 0;

      default:
        break;
    }
    return DefWindowProcW(hwnd, msg, wp, lp);
  }

  HINSTANCE hInst_ = nullptr;
  HWND hwnd_ = nullptr;
  HWND editHwnd_ = nullptr;
  HFONT editFont_ = nullptr;
  HBRUSH editBgBrush_ = nullptr;
  WNDPROC origEditProc_ = nullptr;
  HWND fontSearchHwnd_ = nullptr;
  HFONT fontSearchFont_ = nullptr;
  HBRUSH fontSearchBgBrush_ = nullptr;
  WNDPROC origFontSearchProc_ = nullptr;
  float fontSearchFontScale_ = 0.0f;
  int fontSearchTextHeightPx_ = 20;
  RECT lastFontSearchRect_{};
  std::wstring fontSearchQuery_;
  bool fontSearchFocused_ = false;
  HWND credHwnd_ = nullptr;

  std::wstring pipeName_;
  std::string profileId_;
  bool localMode_ = false;
  bool localElevated_ = false;
  HANDLE localMutex_ = nullptr;
  std::string pendingFocusSessionId_;
  std::string appTheme_ = "dark";
  std::wstring deviceName_ = L"远程设备";
  std::wstring routeBadge_;
  bool tunnelConnected_ = false;
  bool pipeDisconnected_ = false;
  uint64_t localBridgeRetryAtMs_ = 0;
  int localBridgeRetryAttempt_ = 0;
  bool hasSavedCreds_ = false;
  std::string savedUser_;
  std::string savedDomain_;
  std::string defaultUser_;
  std::string hostOs_;
  std::vector<ShellOption> shells_;

  TermPrefs prefs_{};
  ColorScheme scheme_{};
  TermRenderer renderer_;
  PipeClient pipe_;

  std::vector<std::unique_ptr<TabState>> tabs_;
  std::set<std::string> recentlyKilled_;
  uint32_t nextLocalId_ = 1;
  uint32_t nextStagePasteReqId_ = 0;
  uint32_t activeTabId_ = 0;
  uint32_t editingTabId_ = 0;
  bool initSyncDone_ = false;

  bool showEmptyCard_ = true;
  std::wstring emptyTitle_ = L"正在连接目标终端...";
  std::wstring emptyDesc_ = L"复用现有加密长连接隧道...";
  bool emptyShowRetry_ = false;
  std::wstring toastText_;

  std::wstring imeCompStr_;
  int imeCursorPos_ = 0;
  wchar_t highSurrogate_ = 0;
  bool suppressNextChar_ = false;

  bool focused_ = true;
  bool trayNotifyAdded_ = false;
  uint32_t trayNotifyTabId_ = 0;
  bool windowReady_ = false;
  bool lastDwmApplied_ = false;
  bool lastDwmZoomed_ = false;
  COLORREF lastDwmCaptionCol_ = 0;
  COLORREF lastDwmBorderCol_ = 0;
  std::wstring lastWindowTitle_;
  bool inSizeMove_ = false;
  bool cursorBlinkOn_ = true;
  bool mouseTracking_ = false;
  int hoveredTabIdx_ = -1;
  bool hoveredTabClose_ = false;
  int hoverUrlRow_ = -1;
  int hoverUrlStartCol_ = 0;
  int hoverUrlEndCol_ = 0;
  HitKind hoveredKind_ = HitKind::None;
  std::string hoveredData_;

  bool panelOpen_ = false;
  PanelPage panelPage_ = PanelPage::Home;
  float panelScrollY_ = 0.0f;
  struct PendingPasteModal {
    bool open = false;
    uint32_t tabId = 0;
    std::string rawText;
    int breaks = 0;
    int lineCount = 0;
    int charCount = 0;
    std::vector<std::wstring> previewLines;
    int hiddenLines = 0;
  };
  PendingPasteModal pasteModal_;
  bool orbPressed_ = false;
  bool orbDragging_ = false;
  float orbDownX_ = 0, orbDownY_ = 0;
  float orbOrigX_ = 0, orbOrigY_ = 0;
  float orbDragCurX_ = -1, orbDragCurY_ = -1;
  bool sliderDragging_ = false;
  bool panelScrollDragging_ = false;
  float panelScrollDragOffsetY_ = 0.0f;
  bool termTileOrderLoaded_ = false;
  std::vector<std::string> termTileOrder_;
  std::vector<std::string> termTileStartOrder_;
  std::string termTilePressedKey_;
  bool termTileDragging_ = false;
  float termTileDownX_ = 0.0f;
  float termTileDownY_ = 0.0f;
  float termTileLastX_ = 0.0f;
  float termTileAnchorX_ = 0.0f;
  float termTileOffsetX_ = 0.0f;
  float termTileWidthDip_ = 80.0f;
  bool scrollbarDragging_ = false;
  TermNetState netState_{};
  bool netProtoExpanded_ = false;
  bool netDraftDirty_ = false;
  std::string netDraftMode_ = "P2P_FIRST";
  std::vector<std::string> netDraftPoolIds_;
  HitKind pressedTitleBtnKind_ = HitKind::None;
  uint32_t pressedTabCloseId_ = 0;
  uint32_t dragTabCandidateId_ = 0;
  bool tabDragging_ = false;
  bool tabReordered_ = false;
  float tabDragStartX_ = 0.0f;
  float tabDragAnchorX_ = 0.0f;
  float tabDragOffsetX_ = 0.0f;
  float tabDragTabW_ = 120.0f;
  float tabScrollX_ = 0.0f;
  bool scrollbarHovered_ = false;
  float scrollbarAlpha_ = 0.0f;
  float spinnerAngle_ = 0.0f;

  enum class SelectMode { None, Char, Word, Line };
  bool selecting_ = false;
  SelectMode selectMode_ = SelectMode::None;
  TermPos selOriginStart_{};
  TermPos selOriginEnd_{};
  bool mouseReportedDown_ = false;
  uint64_t lastDblClickMs_ = 0;
  uint64_t lastClaimMs_ = 0;
  uint64_t lastWheelMs_ = 0;
  int wheelAccum_ = 0;
  int lastDblClickX_ = 0;
  int lastDblClickY_ = 0;

  PendingCredAction pendingCred_{};
};

} // namespace ldq::termui

int WINAPI wWinMain(HINSTANCE hInst, HINSTANCE, LPWSTR, int) {
  SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
  CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);

  int argc = 0;
  LPWSTR* argv = CommandLineToArgvW(GetCommandLineW(), &argc);
  std::wstring pipeName;
  std::string profileId;
  std::string initTheme = "dark";
  std::string focusSessionId;
  bool localMode = false;
  for (int i = 1; i < argc; ++i) {
    std::wstring a = argv[i];
    if (a == L"--pipe" && i + 1 < argc) {
      pipeName = argv[++i];
    } else if (a == L"--profile" && i + 1 < argc) {
      profileId = ldq::termui::wideToUtf8(argv[++i]);
    } else if (a == L"--theme" && i + 1 < argc) {
      initTheme = ldq::termui::wideToUtf8(argv[++i]);
    } else if (a == L"--focus-session" && i + 1 < argc) {
      focusSessionId = ldq::termui::wideToUtf8(argv[++i]);
    } else if (a == L"--local") {
      localMode = true;
    }
  }
  if (argv) LocalFree(argv);

  ldq::termui::TermApp app;
  app.run(hInst, pipeName, profileId, initTheme, localMode, focusSessionId);
  CoUninitialize();
  return 0;
}
