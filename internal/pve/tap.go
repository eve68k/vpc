package pve

import "fmt"

func TapName(vmid, netIndex int) string {
	return fmt.Sprintf("tap%di%d", vmid, netIndex)
}
