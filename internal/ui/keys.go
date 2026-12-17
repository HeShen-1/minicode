package ui

import tea "charm.land/bubbletea/v2"

// 按键匹配谓词统一校验真实 Code/Mod/Text 字段，拒绝多字符 KeyExtended 伪造与误匹配。

func isCtrlC(k tea.Key) bool {
	return k.Code == 'c' && k.Mod == tea.ModCtrl && k.Text == ""
}

func isCtrlD(k tea.Key) bool {
	return k.Code == 'd' && k.Mod == tea.ModCtrl && k.Text == ""
}

func isCtrlO(k tea.Key) bool {
	return k.Code == 'o' && k.Mod == tea.ModCtrl && k.Text == ""
}

func isPlainEnter(k tea.Key) bool {
	if k.Text != "" {
		return false
	}
	if k.Code == tea.KeyEnter && k.Mod == 0 {
		return true
	}
	return k.Code == 'm' && k.Mod == tea.ModCtrl
}

func isPlainEsc(k tea.Key) bool {
	return k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == ""
}

func isPlainBackspace(k tea.Key) bool {
	return k.Code == tea.KeyBackspace && k.Mod == 0 && k.Text == ""
}

func isImagePasteKey(k tea.Key) bool {
	if k.IsRepeat || k.Text != "" {
		return false
	}
	return k.Code == 'v' && (k.Mod == tea.ModCtrl || k.Mod == tea.ModAlt)
}

func isPickerPrevKey(k tea.Key) bool {
	return (k.Code == tea.KeyUp && k.Mod == 0 && k.Text == "") ||
		(k.Code == 'p' && k.Mod == tea.ModCtrl && k.Text == "")
}

func isPickerNextKey(k tea.Key) bool {
	return (k.Code == tea.KeyDown && k.Mod == 0 && k.Text == "") ||
		(k.Code == 'n' && k.Mod == tea.ModCtrl && k.Text == "")
}
