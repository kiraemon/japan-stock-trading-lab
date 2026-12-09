package instanceguard

import (
	"syscall"
	"testing"
)

func TestWindowsGuardRejectsInvalidNameBeforeOpeningMutex(t *testing.T) {
	calls := 0
	guard, err := acquireWithMutex("invalid\x00name", func(*uint16) (uintptr, error) {
		calls++
		return 0, nil
	})
	if guard != nil || err == nil || err.Error() != "起動ロック名が不正です" || calls != 0 {
		t.Fatalf("invalid name reached the OS or returned ownership: guard=%v calls=%d err=%v", guard, calls, err)
	}
}

func TestWindowsGuardRejectsFailedMutexCreation(t *testing.T) {
	guard, err := acquireWithMutex("Local\\JSA.Test.FailedCreate", func(name *uint16) (uintptr, error) {
		if name == nil {
			t.Fatal("a nil name would create an unnamed mutex")
		}
		return 0, syscall.ERROR_ACCESS_DENIED
	})
	if guard != nil || err == nil || err.Error() != "起動ロックを取得できません。別セッションの起動状態と権限を確認してください" {
		t.Fatalf("failed creation was treated as acquired: %v, %v", guard, err)
	}
}
