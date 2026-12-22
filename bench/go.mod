// bench/ 아래는 벤치마크 데이터(예제 저장소·과제)다. 과제 파일에 일부러 컴파일되지 않는 조각(덧씌울 테스트)이
// 있으므로 steward 모듈의 go build·vet·test ./...에서 빼려고 별도 모듈로 둔다. 코드는 cmd/steward-bench에 있다.
module stewardbench.invalid/data

go 1.23
