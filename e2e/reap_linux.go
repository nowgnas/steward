package e2e

import "syscall"

// prSetChildSubreaper는 prctl(PR_SET_CHILD_SUBREAPER)다. syscall 패키지는 일부 아키텍처에만 이 상수를 둔다.
const prSetChildSubreaper = 0x24

// BecomeSubreaper는 이 프로세스를 하위 프로세스 수거자로 만든다. 강제 종료 시나리오에서 부모(steward)가 먼저 죽은
// 워커는 이 프로세스의 자식이 되므로 Reap으로 거둘 수 있다. 수거자가 없으면 init이 좀비를 거두지 않는 컨테이너에서
// 죽은 워커 PID가 신호 0에 살아 있는 것처럼 보인다.
func BecomeSubreaper() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		return errno
	}
	return nil
}

// Reap은 고아가 되어 이 프로세스로 넘어온 pid를 거둔다(이미 거뒀거나 자식이 아니면 아무것도 하지 않음).
func Reap(pid int) {
	var ws syscall.WaitStatus
	_, _ = syscall.Wait4(pid, &ws, 0, nil)
}
