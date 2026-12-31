package main

// MacAudioDriverStatus reports local macOS virtual microphone driver readiness.
type MacAudioDriverStatus struct {
	State              string `json:"state"`
	Installed          bool   `json:"installed"`
	Active             bool   `json:"active"`
	BundledAvailable   bool   `json:"bundledAvailable"`
	UpdateAvailable    bool   `json:"updateAvailable"`
	BlackHoleAvailable bool   `json:"blackHoleAvailable"`
	Detail             string `json:"detail"`
}

// MacAudioDriverActionResult reports the outcome of installing or uninstalling LDQRemoteAudio.driver.
type MacAudioDriverActionResult struct {
	Message string               `json:"message"`
	Status  MacAudioDriverStatus `json:"status"`
}

type macAudioDriverProbe struct {
	Installed          bool
	Active             bool
	BundledAvailable   bool
	UpdateAvailable    bool
	BlackHoleAvailable bool
}

func classifyMacAudioDriverStatus(p macAudioDriverProbe) MacAudioDriverStatus {
	st := MacAudioDriverStatus{
		Installed:          p.Installed,
		Active:             p.Active,
		BundledAvailable:   p.BundledAvailable,
		UpdateAvailable:    p.UpdateAvailable,
		BlackHoleAvailable: p.BlackHoleAvailable,
	}
	switch {
	case p.Installed && p.Active && p.UpdateAvailable:
		st.State = "update_available"
		st.Detail = "LDQ Remote Microphone 已就绪，检测到随应用附带的新版驱动可一键更新"
	case p.Installed && p.Active:
		st.State = "ready"
		st.Detail = "已就绪（远端会议或录音软件请选择 LDQ Remote Microphone）"
	case p.Installed && !p.Active:
		st.State = "not_loaded"
		st.Detail = "已检测到驱动文件，但系统音频服务尚未加载，请点击“重新加载驱动”刷新 CoreAudio"
	case p.BlackHoleAvailable:
		st.State = "blackhole_fallback"
		st.Detail = "未安装内置驱动，当前可兼容使用 BlackHole 2ch；建议一键安装内置驱动以获得独立纯麦克风体验"
	default:
		st.State = "not_installed"
		if p.BundledAvailable {
			st.Detail = "未安装虚拟麦克风驱动（点击一键安装即可生效）"
		} else {
			st.Detail = "未安装虚拟麦克风驱动（请通过正式 .pkg 安装包安装或重新安装 LDQ远程.app）"
		}
	}
	return st
}
