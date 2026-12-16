package sessions

import (
	"path/filepath"
	"strings"
	"time"
)

// LatestSession 本项目最新的一个会话(欢迎卡「上次」格,#93),excludePath 是当前
// 正在写入的会话文件(首问落盘后它就是最新,但它是「这次」不是「上次」)。
// 与 Latest(#52 --continue)不同、不走 List:它会把每个会话文件扫到 EOF(#58 rename 在文件尾),不能上启动
// 路径;这里只按文件名时间戳挑出最新的一个,再只读这一个文件的头。
// root 空 / 项目目录不存在 → false。
func LatestSession(root, cwd, excludePath string) (SessionInfo, bool) {
	paths, err := sessionPaths(root, cwd)
	if err != nil {
		return SessionInfo{}, false
	}
	var newest string
	var newestAt time.Time
	for _, path := range paths {
		name := filepath.Base(path)
		if excludePath != "" && path == excludePath {
			continue
		}
		at := timestampFromStem(strings.TrimSuffix(name, ".jsonl"))
		// 同时间戳(秒级)按文件名分先后,与 List 的次键一致。
		if newest == "" || at.After(newestAt) || at.Equal(newestAt) && name > filepath.Base(newest) {
			newest, newestAt = path, at
		}
	}
	if newest == "" {
		return SessionInfo{}, false
	}
	return readHead(newest), true
}
