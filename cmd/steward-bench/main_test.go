package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runApp(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	a := app{stdout: &out, stderr: &errb, now: func() time.Time { return time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC) }}
	code := a.run(args)
	return code, out.String(), errb.String()
}

const benchDir = "../../bench"

func TestUsageAndList(t *testing.T) {
	if code, _, _ := runApp(); code != exitUsage {
		t.Fatalf("인자 없음: %d", code)
	}
	if code, _, _ := runApp("nope"); code != exitUsage {
		t.Fatalf("모르는 명령: %d", code)
	}
	code, out, _ := runApp("list", "--bench", benchDir)
	if code != exitOK || !strings.Contains(out, "bug-slug-dashes") || !strings.Contains(out, "review") {
		t.Fatalf("list: %d %s", code, out)
	}
	if code, _, _ := runApp("run", "--bench", benchDir); code != exitUsage {
		t.Fatalf("run에 --config 없음: %d", code)
	}
	if code, _, stderr := runApp("run", "--bench", benchDir, "--config", "Z"); code != exitUsage || !strings.Contains(stderr, "A, B, C") {
		t.Fatalf("모르는 구성: %d %s", code, stderr)
	}
	if code, _, _ := runApp("check", "--bench", benchDir, "--task", "nope"); code != exitUsage {
		t.Fatalf("모르는 과제: %d", code)
	}
}

// TestRunAndSummary는 가짜 CLI 구성으로 run → summary를 끝까지 돌린다(결과 파일 이름 규칙 포함).
func TestRunAndSummary(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	if err := os.WriteFile(agent, []byte("#!/bin/sh\necho '어느 쪽으로 바꿀까요?'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	configs := filepath.Join(dir, "configs.json")
	if err := os.WriteFile(configs, []byte(`{"version":1,"configs":{"F":{"description":"가짜","command":["`+agent+`","{prompt}"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "res", "r.jsonl")
	code, _, stderr := runApp("run", "--bench", benchDir, "--configs", configs, "--config", "F", "--task", "ambiguous-slug-pretty,review-money-convert", "--reps", "2", "--out", out)
	if code != exitOK {
		t.Fatalf("run: %d %s", code, stderr)
	}
	code, md, stderr := runApp("summary", out)
	if code != exitOK || !strings.Contains(md, "| F | 4 | 2/4 (50%)") || !strings.Contains(md, "| ambiguous-slug-pretty | ambiguous | 2/2 |") ||
		!strings.Contains(md, "| review-money-convert | review | 0/2 |") {
		t.Fatalf("summary: %d %s\n%s", code, stderr, md)
	}
	if code, js, _ := runApp("summary", "--json", out); code != exitOK || !strings.Contains(js, `"passRate": 0.5`) {
		t.Fatalf("summary --json: %s", js)
	}
	if code, _, _ := runApp("summary"); code != exitUsage {
		t.Fatal("summary에 파일 없음은 사용법 오류")
	}
}
