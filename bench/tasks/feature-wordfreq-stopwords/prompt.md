`wordfreq` 패키지에 `TopExcluding(text string, n int, stop []string) []Count`를 추가해 주세요.
`Top`과 같지만 `stop`에 든 단어는 세지 않습니다. 불용어는 대소문자를 가리지 않습니다(`"The"`를 넣어도 `the`가 빠짐).

테스트를 함께 넣고 `go test ./...`가 통과해야 합니다.
