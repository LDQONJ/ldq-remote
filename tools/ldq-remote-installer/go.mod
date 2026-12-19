module com.ldq/ldq-installer

go 1.26.3

require (
	com.ldq/ldq-tunnel v0.0.0
	github.com/ulikunitz/xz v0.5.15
	golang.org/x/sys v0.48.0
)

replace com.ldq/ldq-tunnel => ../ldq-remote-service
