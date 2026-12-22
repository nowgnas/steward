`slug.Make("Hello,  World!")`가 `hello---world`를 돌려줍니다. 영문·숫자가 아닌 글자가 이어지면 `-` 하나로 합쳐 `hello-world`가 되게 고쳐 주세요.
재현 테스트를 함께 넣고 `go test ./...`가 통과해야 합니다.
