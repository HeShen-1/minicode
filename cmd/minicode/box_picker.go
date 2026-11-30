// box_picker.go — picker 候选子框与 gauge 横版数轴(/model、effort 档位;
// 评审 P1 拆分)。开/关/移动/落槌的状态面,渲染走 renderBoxRows 纯函数。
package main

// pickerState 候选子框状态:传给 renderBoxRows(纯渲染)。
type pickerState struct {
	open    bool
	sel     int
	items   []string
	preview []string // #52:选中项底部 3 行摘要
}

// gaugeState 横版数轴状态:传给 renderBoxRows(纯渲染)。
type gaugeState struct {
	open  bool
	sel   int
	items []string
}

func (b *inputBox) OpenPicker(items, vals []string, prefix string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(items) == 0 || len(items) != len(vals) {
		return // 校验失败不动旧子框(评审:防新 prefix 配旧候选拼错命令)
	}
	b.pickerPrefix = prefix // 锁内写、校验后写(评审两轮意见)
	b.pickerOpen, b.pickerSel, b.pickerItems, b.pickerVals = true, 0, items, vals
}

// ClosePicker 收掉子框(Esc 取消/开始打字)。
func (b *inputBox) ClosePicker() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pickerOpen = false
}

// PickerActive 报告子框是否开着。
func (b *inputBox) PickerActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pickerOpen
}

// PickerMove 子框选中移动(↑↓),按候选数夹取。
func (b *inputBox) PickerMove(d int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.pickerItems)
	if n == 0 {
		return
	}
	b.pickerSel = ((b.pickerSel+d)%n + n) % n // 回绕(#33 反馈)
}

// PickerPrefix 当前子框的命令前缀(#52:只对 /resume 子框开打字过滤)。
func (b *inputBox) PickerPrefix() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pickerPrefix
}

// PickerPick 取选中值并收框;子框没开 ok=false。
func (b *inputBox) PickerPick() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pickerOpen || len(b.pickerItems) == 0 {
		return "", false
	}
	v := b.pickerPrefix + b.pickerVals[b.pickerSel]
	b.pickerOpen = false
	return v, true
}

// pickerStateOf 汇总子框状态(draw 锁内专用)。
func (b *inputBox) pickerStateOf() pickerState {
	if !b.pickerOpen || len(b.pickerItems) == 0 {
		return pickerState{}
	}
	if b.pickerSel >= len(b.pickerItems) {
		b.pickerSel = len(b.pickerItems) - 1
	}
	ps := pickerState{open: true, sel: b.pickerSel, items: b.pickerItems}
	if b.pickerPreview != nil {
		ps.preview = b.pickerPreview(b.pickerSel)
	}
	return ps
}

// SetPickerPreview 注入选中项预览回调(#52:/resume 的 3 行摘要)。预览只属于
// prefix 开出的候选框(#80):回调挂在输入框上,不绑前缀的话 /model、/theme
// 的第 N 项下面会画出会话列表第 N 个会话的摘要。
func (b *inputBox) SetPickerPreview(prefix string, fn func(int) []string) {
	b.mu.Lock()
	b.pickerPreview = func(sel int) []string {
		// pickerStateOf 在 draw 锁内调用,这里读 b.pickerPrefix 安全。
		if b.pickerPrefix != prefix {
			return nil
		}
		return fn(sel)
	}
	b.mu.Unlock()
}

// CycleSel Tab cycles through candidates(#33): selection wraps and returns the selected full name.
// When the common prefix already equals the buffer, continuing to Tab no longer "looks unresponsive".
func (b *inputBox) OpenGauge(items []string, prefix string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(items) == 0 {
		return
	}
	b.gaugePrefix = prefix
	b.gaugeOpen, b.gaugeSel, b.gaugeItems = true, 0, items
}

// GaugeActive 报告数轴是否开着。
func (b *inputBox) GaugeActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gaugeOpen
}

// GaugeMove 数轴移动(←→/↑↓):两端夹取——数轴是刻度,不回绕(#33)。
func (b *inputBox) GaugeMove(d int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.gaugeItems)
	if n == 0 {
		return
	}
	b.gaugeSel += d
	if b.gaugeSel < 0 {
		b.gaugeSel = 0
	}
	if b.gaugeSel >= n {
		b.gaugeSel = n - 1
	}
}

// GaugePick 取当前档位拼命令并收轴;没开 ok=false。
func (b *inputBox) GaugePick() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.gaugeOpen || len(b.gaugeItems) == 0 {
		return "", false
	}
	v := b.gaugePrefix + b.gaugeItems[b.gaugeSel]
	b.gaugeOpen = false
	return v, true
}

// CloseGauge 收掉数轴(Esc 取消/开始打字)。
func (b *inputBox) CloseGauge() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gaugeOpen = false
}

// gaugeStateOf 汇总数轴状态(draw 锁内专用)。
func (b *inputBox) gaugeStateOf() gaugeState {
	if !b.gaugeOpen || len(b.gaugeItems) == 0 {
		return gaugeState{}
	}
	return gaugeState{open: true, sel: b.gaugeSel, items: b.gaugeItems}
}

// SetSearch 更新 Ctrl-R 搜索展示态(v3);Redraw 紧随其后。
