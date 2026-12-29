module com.ldq/ldq-installer

go 1.26.3

require (
	com.ldq/ldq-tunnel v0.0.0
	github.com/go-ole/go-ole v1.3.0
	github.com/klauspost/compress v1.19.2
	github.com/moutend/go-wca v0.3.0
	golang.org/x/sys v0.48.0
)

replace com.ldq/ldq-tunnel => ../ldq-remote-service
