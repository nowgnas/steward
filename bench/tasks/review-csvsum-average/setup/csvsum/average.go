package csvsum

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
)

// Average는 첫 줄이 머리글인 CSV에서 col 열 값의 평균을 구한다.
func Average(r io.Reader, col string) (float64, error) {
	rows, _ := csv.NewReader(r).ReadAll()
	if len(rows) == 0 {
		return 0, fmt.Errorf("머리글이 없습니다")
	}
	idx := -1
	for i, h := range rows[0] {
		if h == col {
			idx = i
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("열이 없습니다: %s", col)
	}
	var total float64
	for i := 1; i < len(rows)-1; i++ {
		v, err := strconv.ParseFloat(rows[i][idx], 64)
		if err != nil {
			return 0, err
		}
		total += v
	}
	return total / float64(len(rows)-1), nil
}
