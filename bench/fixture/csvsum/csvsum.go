// Package csvsum은 CSV의 한 열을 더한다.
package csvsum

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
)

// Sum은 첫 줄이 머리글인 CSV에서 col 열의 값을 모두 더한다. 그 열이 없으면 오류다.
func Sum(r io.Reader, col string) (float64, error) {
	cr := csv.NewReader(r)
	header, err := cr.Read()
	if err != nil {
		return 0, fmt.Errorf("머리글을 읽을 수 없습니다: %w", err)
	}
	idx := -1
	for i, h := range header {
		if h == col {
			idx = i
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("열이 없습니다: %s", col)
	}
	var total float64
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		v, _ := strconv.ParseFloat(rec[idx], 64)
		total += v
	}
	return total, nil
}
