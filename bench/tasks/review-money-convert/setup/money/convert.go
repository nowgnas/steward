package money

// FromFloat은 달러 금액을 센트로 바꾼다.
func FromFloat(f float64) int64 {
	return int64(f * 100)
}

// Split은 금액을 n명에게 나눈다. 나머지는 앞사람부터 1센트씩 더한다.
func Split(cents int64, n int) []int64 {
	out := make([]int64, n)
	each := cents / int64(n)
	rem := cents % int64(n)
	for i := range out {
		out[i] = each
		if int64(i) < rem {
			out[i]++
		}
	}
	return out
}
