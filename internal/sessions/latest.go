package sessions

import "time"

// LatestSession 按 session_meta 的开始时间选中一场，再读取该场的显示摘要。
func LatestSession(root, cwd, excludePath string) (SessionInfo, bool) {
	paths, err := sessionPaths(root, cwd)
	if err != nil {
		return SessionInfo{}, false
	}
	path := latestPath(paths, excludePath)
	if path == "" {
		return SessionInfo{}, false
	}
	return readHead(path), true
}

func latestPath(paths []string, exclude string) string {
	var latest string
	var started time.Time
	for _, path := range paths {
		if path == exclude {
			continue
		}
		meta, ok := auditMeta(path)
		if !ok {
			continue
		}
		as := *meta.StartedAt
		if latest == "" || as.After(started) || as.Equal(started) && auditID(path) > auditID(latest) {
			latest, started = path, as
		}
	}
	return latest
}
