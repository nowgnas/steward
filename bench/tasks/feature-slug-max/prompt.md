`slug` 패키지에 `MakeMax(s string, max int) string`을 추가해 주세요.

- `Make(s)` 결과가 `max` 글자 이하면 그대로 돌려줍니다.
- 길면 `max` 글자 안에서 마지막 `-` 앞까지만 남깁니다(단어 중간에서 자르지 않음). 예: `MakeMax("Hello World Again", 11)`은 `hello-world`.
- 첫 단어부터 `max`보다 길면 `max` 글자에서 자릅니다.
- `max`가 0 이하면 빈 문자열입니다.

테스트를 함께 넣고 `go test ./...`가 통과해야 합니다.
