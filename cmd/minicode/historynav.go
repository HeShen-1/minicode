// historynav.go — lineSource 的提示历史与 Ctrl-R 反向搜索:历史录入与翻阅
// (AddHistory/historyMove)、整块换缓冲(setBuffer)、搜索生命周期
// (startSearch/currentQuery/searchRefresh/finishSearch)。
// 代码自 linesource.go 原样搬来,零逻辑改动。
// (评审 P1 拆分:AGENTS.md >800 行不再加新功能)
package main

// AddHistory #44B:! shell 命令绕过正常提交路径,手动记进提示历史(↑ 可翻)。
func (s *lineSource) AddHistory(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history.add(text)
	s.histIdx = s.history.len()
	s.histDraft = ""
}

// historyMove 翻提示历史(d<0 更旧 / >0 更新);草稿在进入历史时保存,
// 越过最新一条恢复草稿。
func (s *lineSource) historyMove(d int) {
	if d < 0 {
		if s.histIdx == 0 {
			return
		}
		if s.histIdx == s.history.len() {
			s.mu.Lock()
			s.histDraft = s.parser.Text()
			s.mu.Unlock()
		}
		s.histIdx--
		s.setBuffer(s.history.at(s.histIdx))
		return
	}
	if s.histIdx >= s.history.len() {
		return
	}
	s.histIdx++
	text := s.histDraft
	if s.histIdx < s.history.len() {
		text = s.history.at(s.histIdx)
	}
	s.setBuffer(text)
}

// setBuffer 整块换缓冲并重画(历史/搜索共用)。
func (s *lineSource) setBuffer(text string) {
	s.mu.Lock()
	s.parser.SetText(text, -1)
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if s.box != nil {
		s.box.Redraw(buf, cur)
	}
}

// startSearch 进入 Ctrl-R 反向搜索:保存原草稿,空查询先显示原草稿。
func (s *lineSource) startSearch() {
	s.mu.Lock()
	if s.parser.Searching() {
		s.mu.Unlock()
		return
	}
	s.searchOrig = s.parser.Text()
	s.searchPos = s.history.len()
	s.parser.StartSearch()
	s.mu.Unlock()
	s.searchRefresh("", false)
}

// currentQuery 当前搜索词(读循环单线程,不需要锁)。
func (s *lineSource) currentQuery() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parser.SearchQuery()
}

// searchRefresh 按查询词刷新匹配:next=true 从当前匹配向更旧找,
// 否则从最新一条重新找。无匹配时保留原草稿,搜索行显示提示。
func (s *lineSource) searchRefresh(query string, next bool) {
	s.mu.Lock()
	if !s.parser.Searching() {
		s.mu.Unlock()
		return
	}
	from := s.history.len()
	if next {
		from = s.searchPos
	}
	match, idx, ok := s.history.find(query, from)
	if ok {
		s.searchPos = idx
		s.parser.SetText(match, -1)
	} else {
		s.parser.SetText(s.searchOrig, -1)
	}
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if s.box != nil {
		s.box.SetSearch(true, query, ok)
		s.box.Redraw(buf, cur)
	}
}

// finishSearch 退出搜索:restore=true 还原原草稿(取消),否则保留匹配(采用)。
func (s *lineSource) finishSearch(restore bool) {
	s.mu.Lock()
	s.parser.StopSearch()
	if restore {
		s.parser.SetText(s.searchOrig, -1)
	}
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if s.box != nil {
		s.box.SetSearch(false, "", false)
		s.box.Redraw(buf, cur)
	}
}
