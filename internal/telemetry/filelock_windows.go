package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var statusKernel = syscall.NewLazyDLL("kernel32.dll")
var statusCreateMutex = statusKernel.NewProc("CreateMutexW")
var statusReleaseMutex = statusKernel.NewProc("ReleaseMutex")

// Exclude status readers during replacement on Windows, including other app
// processes/sessions. This short file lock is unrelated to broker ownership.
// Mutex ownership is thread-bound; retain this OS thread until release.
func lockFile(path string) (func(), error) {
	return lockFileWithMutex(path, openStatusMutex)
}

func lockFileWithMutex(path string, openMutex func(string) uintptr) (func(), error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, errors.New("状態記録のパスを確認できません")
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(absolute))))
	name := `Global\JSA.Status.` + hex.EncodeToString(sum[:16])
	runtime.LockOSThread()
	handle := openMutex(name)
	if handle == 0 {
		runtime.UnlockOSThread()
		return nil, errors.New("状態記録のロックを開けません")
	}
	result, err := syscall.WaitForSingleObject(syscall.Handle(handle), 1000)
	if err != nil || (result != 0 && result != 0x80) {
		syscall.CloseHandle(syscall.Handle(handle))
		runtime.UnlockOSThread()
		return nil, errors.New("状態記録のロックを取得できません")
	}
	return func() {
		statusReleaseMutex.Call(handle)
		syscall.CloseHandle(syscall.Handle(handle))
		runtime.UnlockOSThread()
	}, nil
}

func openStatusMutex(name string) uintptr {
	// The mutex name is a fixed ASCII prefix followed by hex, with no NULs.
	wide := utf16.Encode([]rune(name + "\x00"))
	handle, _, _ := statusCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(&wide[0])))
	runtime.KeepAlive(wide)
	return handle
}
