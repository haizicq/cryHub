// 根模块只用于「工作区聚合校验」：仓库真正的代码在 client/、shared/、web/ 三个子模块。
//
// 没有这一层时，`go.work` 里没有根模块，根目录 `go build ./...` / `go test ./...`
// 会直接失败（pattern ./...: directory prefix . does not contain modules listed in go.work）。
// 这里只放一个不依赖任何子模块的空包，保证根目录命令可跑通，同时不把子模块代码
// 拖进根模块的包图（子模块仍是独立 module，由 go.work 统一管理）。
module cryhub

go 1.26.0
