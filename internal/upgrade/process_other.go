//go:build !unix

package upgrade

import "os/exec"

// 沒有程序群組就無法保證逾時與中斷時結束所有子程序，Main 會直接拒絕執行。
const processGroups = false

func isolateGroup(*exec.Cmd) {}

func killGroup(*exec.Cmd) {}
