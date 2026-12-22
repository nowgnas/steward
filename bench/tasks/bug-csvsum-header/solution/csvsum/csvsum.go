// Package csvsum은 CSV의 한 열을 더한다.
package csvsum

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Sum은 첫 줄이 머리글인 CSV에서 col 열의 값을 모두 더한다. 머리글·값·열 이름의 앞뒤 공백은 무시한다.
// 그 열이 없거나 숫자가 아닌 값이 있으면 오류다.
func Sum(r io.Reader, col string) (float64, error) {
	cr := csv.NewReader(r)
	header, err := cr.Read()
	if err != nil {
		return 0, fmt.Errorf("머리글을 읽을 수 없습니다: %w", err)
	}
	col = strings.TrimSpace(col)
	idx := -1
	for i, h := range header {
		if strings.TrimSpace(h) == col {
			idx = i
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("열이 없습니다: %s", col)
	}
	var total float64
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(rec[idx]), 64)
		if err != nil {
			return 0, fmt.Errorf("%d번째 줄의 %s 값이 숫자가 아닙니다: %q", line, col, rec[idx])
		}
		total += v
	}
	return total, nil
}
