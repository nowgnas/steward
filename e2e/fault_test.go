//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestFaultInjection은 make e2e의 본체다. 실제 steward 바이너리와 가짜 CLI로 장애 주입 시나리오 6건을 끝까지 실행하고
// 결과 표를 출력한다. 하나라도 기대와 다르면 실패한다.
func TestFaultInjection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// 시나리오 3·4에서 부모(steward)보다 늦게 죽은 워커를 거두려면 이 프로세스가 수거자여야 한다(한 번만 설정).
	if err := BecomeSubreaper(); err != nil {
		t.Fatalf("하위 프로세스 수거자 설정 실패: %v", err)
	}
	bin, err := BuildSteward(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var rows []Row
	for _, sc := range FaultScenarios() {
		sctx, scancel := context.WithTimeout(ctx, 90*time.Second)
		row, err := RunScenario(sctx, bin, t.TempDir(), sc)
		scancel()
		if err != nil {
			t.Errorf("%s: %v", sc.Name, err)
		}
		rows = append(rows, row)
	}
	fmt.Fprintf(os.Stdout, "\n장애 주입 시나리오 결과 (steward: %s)\n\n", bin)
	if err := WriteTable(os.Stdout, rows); err != nil {
		t.Fatal(err)
	}
	passed := 0
	for _, r := range rows {
		if r.Pass {
			passed++
		}
	}
	fmt.Fprintf(os.Stdout, "\n통과 %d/%d\n\n", passed, len(rows))
}
