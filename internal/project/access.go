package project

import (
	"os"
	"syscall"
)

const (
	accessRead  = 4 // R_OK
	accessWrite = 2 // W_OK
	accessExec  = 1 // X_OK
)

// readMode는 읽기 진단에 볼 권한이다. 폴더는 안을 보려면 들어가기(x) 권한도 있어야 한다.
func readMode(st os.FileInfo) uint32 {
	if st.IsDir() {
		return accessRead | accessExec
	}
	return accessRead
}

// accessible은 이 프로세스(관리 세션과 같은 사용자)가 경로를 읽거나 쓸 수 있는지 access(2)로 본다.
func accessible(p string, mode uint32) bool { return syscall.Access(p, mode) == nil }
