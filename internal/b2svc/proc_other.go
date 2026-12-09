//go:build !unix

package b2svc

func processAlive(pid int) bool {
	return false
}
