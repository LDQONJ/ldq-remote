//go:build windows

package main

import (
	"fmt"
	"testing"
	"time"
)

func TestWriteAndDeleteWindowsRdpCredential(t *testing.T) {
	target := fmt.Sprintf("TERMSRV/ldq-unit-test-%d.invalid", time.Now().UnixNano())
	user := `CORP\Alice`
	pass := "P@ssw0rd-测试密钥!"

	t.Cleanup(func() {
		DeleteTemporaryRdpCredential(target)
	})
	if err := writeTemporaryRdpCredential(target, user, pass); err != nil {
		t.Fatalf("writeTemporaryRdpCredential: %v", err)
	}
	gotUser, gotPass, gotPersist, err := readTemporaryRdpCredentialForTest(target)
	if err != nil {
		t.Fatalf("readTemporaryRdpCredentialForTest: %v", err)
	}
	if gotUser != user || gotPass != pass || gotPersist != winCredPersistSession {
		t.Fatalf("credential roundtrip mismatch: user=%q pass=%q persist=%d", gotUser, gotPass, gotPersist)
	}

	DeleteTemporaryRdpCredential(target)
	if _, _, _, rErr := readTemporaryRdpCredentialForTest(target); rErr == nil {
		t.Fatalf("expected credential to be deleted after DeleteTemporaryRdpCredential")
	}
}
