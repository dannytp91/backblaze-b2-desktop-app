//go:build !unix && !windows

package b2svc

func processAlive(pid int) bool {
	return false
}
