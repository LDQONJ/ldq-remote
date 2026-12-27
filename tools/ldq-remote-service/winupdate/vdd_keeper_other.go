//go:build !windows && !linux

package winupdate

const (
	VddKeeperExeName         = "ldq-vdd-keeper.exe"
	VddKeeperProtocolVersion = 1
)

func IsVddKeeperPipeListening(uint32) bool { return false }
func IsVddKeeperHoldingDisplay() bool      { return false }
func HoldVddKeeperForUpdate(int) bool      { return false }
func ShutdownVddKeeper()                   {}
