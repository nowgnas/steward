package project

import "syscall"

const (
	accessRead  = 4 // R_OK
	accessWrite = 2 // W_OK
)

// accessible은 이 프로세스(관리 세션과 같은 사용자)가 경로를 읽거나 쓸 수 있는지 access(2)로 본다.
func accessible(p string, mode uint32) bool { return syscall.Access(p, mode) == nil }
