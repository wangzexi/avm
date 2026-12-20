module local.avm/vm

go 1.27.3

require (
	github.com/Code-Hex/vz/v4 v4.0.0-20261123071726-0ec4d9e82d53
	github.com/egoist/mygo v0.9.2
	github.com/go-git/go-billy/v5 v5.9.2
	github.com/willscott/go-nfs v0.1.0
	github.com/willscott/go-nfs-client v0.0.0-20261119163802-435f28074572
	golang.org/x/crypto v0.57.0
	golang.org/x/sys v0.50.0
)

require (
	github.com/ebitengine/purego v0.11.3 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/rasky/go-xdr v0.0.0-20170124162913-1a41d1a06c93 // indirect
	golang.org/x/image v0.46.0 // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.59.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

// v0.59.0 会引入当前离线构建缓存未提供的 x/net 与 x/text 版本。
exclude golang.org/x/crypto v0.59.0

replace github.com/willscott/go-nfs => ../third_party/go-nfs
