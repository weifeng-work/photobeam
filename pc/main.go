package main

// PhotoBeam Receiver 入口：配置、身份、UDP 发现、TCP 监听、托盘

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows/registry"
)

func main() {
	defer func() {
		// 崩溃取证 [R-20]：panic 写退出码与最后 200 条日志
		if r := recover(); r != nil {
			logf("PANIC: %v", r)
			writeCrashDump(r)
			os.Exit(3)
		}
	}()

	// 监护进程模式（隐藏）：只盯着主进程，主进程异常消失就把它拉起来
	// [Stage 5 第五轮 · L] 不需要注册系统计划任务 → 不需要提权/用户单独授权
	if len(os.Args) == 2 && os.Args[1] == supervisorFlag {
		runSupervisor()
		return
	}

	// 隐藏自检入口：PhotoBeam.exe --test-clipboard <图片路径>
	// 直接跑 剪贴板管线（解码→DIB→写入→10 秒还原），结果打印到 stdout
	if len(os.Args) == 3 && os.Args[1] == "--test-clipboard" {
		cfg = loadConfig()
		testClipboard(os.Args[2])
		return
	}

	// DPI 感知 [F-07]：不声明则 GetSystemMetrics/弹窗坐标被虚拟化，缩放屏上模糊且右下角跑偏
	// PER_MONITOR_AWARE_V2 = -4；失败忽略（Win10 1703 前没有该 API）
	procDpiAware := user32.NewProc("SetProcessDpiAwarenessContext")
	procDpiAware.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4

	cfg = loadConfig()
	identity = loadOrCreateIdentity()
	loadSeenIDs()
	loadDeviceStats() // 状态面板的每设备统计（device_stats.json）

	// 隐藏入口：只开状态面板（不起服务/托盘）。用于不开托盘时快速查看，也方便自动化截图回归。
	if len(os.Args) == 2 && os.Args[1] == "--status-panel" {
		standalonePanel = true
		showStatusWindow()
		select {} // 保持进程存活（窗口自己的消息泵在 goroutine 里）
	}
	// 隐藏入口：把面板文本打到 stdout 后退出（回归测试用，不做窗口）
	if len(os.Args) == 2 && os.Args[1] == "--dump-panel" {
		println(buildStatusText())
		return
	}
	// [修复] 协议 §9.11 要求「.tmp 崩溃后可清理」：启动时清掉接收目录下超过
	// 24 小时的 .part 残留（崩溃/断电留下的半截临时文件）。幂等，失败只记日志。
	cleanupStaleParts()
	logf("PhotoBeam 启动 · 指纹 %s · 保存目录 %s · 本机 IP %s",
		identity.FP(), getSaveDir(), tooltipIP())
	// [Stage 5 第五轮 · L] 把自己的 PID 写进交接文件，并拉起隐藏的监护进程
	writeSupervisorPID()
	startSupervisor()

	// TCP 监听（5416 起探测空闲端口）
	if err := startTCPServer(); err != nil {
		// [PC-3] 原来是 go messageBox(...) 紧接 os.Exit(1) —— 进程先退出，
		// 消息框大概率来不及显示，用户体感是「双击闪退/毫无反应」。
		// 现在：**同步**弹框（等用户点掉再退出）+ 补日志（此前该分支无日志）。
		logErr("TCP 端口 5416-5436 全部被占，无法启动: %v", err)
		messageBox("TCP 端口 5416-5436 全部被占用，无法启动。\n"+
			"请关闭占用这些端口的程序后重新启动 PhotoBeam。\n\n"+err.Error(),
			"PhotoBeam 无法启动")
		os.Exit(1)
	}
	// UDP 发现（5416 固定，被占告警拒绝启动 — 协议 §0 [P0-11]）
	if err := startDiscoveryResponder(); err != nil {
		// [PC-3] 同上：同步弹框 + 补日志（此前该分支连日志都没有）
		logErr("UDP 发现端口 5416 被占用，无法启动发现服务: %v", err)
		messageBox("UDP 发现端口 5416 被占用，无法启动发现服务。\n"+
			"手机将无法通过广播找到本机。\n请释放 5416/udp 后重新启动 PhotoBeam。\n\n"+err.Error(),
			"PhotoBeam 无法启动")
		os.Exit(1)
	}

	// 防火墙规则：首运行尝试以管理员权限预置两条规则（UAC 一次）[P1-11]
	// 注意：ShellExecute(runas) 会阻塞等待 UAC 应答 → 放到独立 goroutine，绝不阻塞监听启动
	go ensureFirewall()

	// 看门狗 [S3-12]：goroutine 数异常（>16，正常基线 5）才落栈取证——平时零输出
	go func() {
		for {
			time.Sleep(60 * time.Second)
			n := runtime.NumGoroutine()
			if n > 16 {
				buf := make([]byte, 1<<20)
				nw := runtime.Stack(buf, true)
				logf("goroutine 异常 %d：STACK DUMP 已写 stack.log", n)
				os.WriteFile(filepath.Join(appDir(), "logs", "stack.log"), buf[:nw], 0o644)
			}
		}
	}()

	// [Stage 5 第五轮 · A1′] 首次启动且**尚未配对过任何设备** → 自动进入待命态，
	// 让第一次配对零学习成本（不用先知道「配对新设备」这个入口）。
	// 有设备之后就不再自动待命 —— 新增设备必须由用户在托盘里显式点「配对新设备」。
	if !hasDevices() {
		armPairing(pairArmFirstRun)
		go func() {
			time.Sleep(1500 * time.Millisecond)
			messageBox("欢迎使用 PhotoBeam。\n\n"+
				"现在请在手机上打开 App，点「② 配对电脑」。\n"+
				"本机已进入「等待新设备」状态（10 分钟内有效），\n"+
				"手机点完 ② 之后，电脑上会弹出配对确认窗，核对两端的 6 位数字即可。\n\n"+
				"（之后再加新手机：电脑托盘 →「配对新设备」）", "PhotoBeam")
		}()
	}

	// 托盘 tooltip 倒计时刷新（仅在待命态下才动，systray.SetTooltip 内部有锁，跨线程安全）
	go func() {
		last := ""
		for {
			time.Sleep(time.Second)
			cur := ""
			if rem := pairingArmRemaining(); rem > 0 {
				cur = fmt.Sprintf("等待%d", rem)
			}
			if cur != last {
				last = cur
				updateTrayTooltip()
			}
		}
	}()

	systray.Run(onReady, onExit)
}

func onReady() {
	systray.SetIcon(trayIconIco) // [修复] 此前漏设图标 → 托盘显示空白
	updateTrayTooltip()

	mStatus := systray.AddMenuItem("状态面板…", "查看连接状态、已同步目录与最近活动")
	mOpen := systray.AddMenuItem("打开接收文件夹", "打开 "+getSaveDir())
	mSetDir := systray.AddMenuItem("接收文件夹…", "更改图片保存目录（立即生效）")
	mPairNew := systray.AddMenuItem("配对新设备", "允许一台新手机接入（2 分钟内有效；配成即失效）")
	mRePair := systray.AddMenuItem("重新配对", "清除已配对设备，下次连接重新走配对流程")
	mDiag := systray.AddMenuItem("导出诊断信息", "生成诊断文本并写入日志目录（不写入剪贴板）")
	mUpdate := systray.AddMenuItem("检查更新", "查询 GitHub 上是否有新版本（只提示，不自动下载/安装）")
	mFW := systray.AddMenuItem("修复防火墙规则", "以管理员权限重建防火墙入站规则")
	mAuto := systray.AddMenuItemCheckbox("开机自启（登录时启动）", "写入当前用户的启动项", autostartFlag())
	mSuper := systray.AddMenuItemCheckbox("崩溃后自动重启", "主进程异常退出时由隐藏监护进程拉起（不需要管理员权限）", supervisorEnabled())
	systray.AddSeparator()
	// [Stage 5 收尾 · 场景D] 剪贴板相关的两项配置原本只能手改 config.json，
	// 改完还得重启进程才生效 → 现在托盘里直接改，**立即生效**。
	mClip := systray.AddMenuItemCheckbox("剪贴板同步：开", "把收到的图片同时写入系统剪贴板（可随时关掉）", clipboardEnabled())
	mClipSec := systray.AddMenuItem(clipSecondsLabel(clipboardSeconds()), "点击切换自动还原时长：30 / 60 / 120 / 300 秒")
	systray.AddSeparator()
	mRestart := systray.AddMenuItem("重启 PhotoBeam", "重新启动接收端（改了 config.json 后用；端口会自动释放）")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("退出", "退出 PhotoBeam")

	syncAutostartCheck(mAuto)

	for {
		select {
		case <-mStatus.ClickedCh:
			showStatusWindow()
		case <-mOpen.ClickedCh:
			openFolder(getSaveDir())
		case <-mSetDir.ClickedCh:
			// [PC-2] 托盘里也能改接收目录（不配对时也能改）
			go goroutineSafe("set-savedir", func() {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				// owner=0：托盘路径没有向导窗这种 TOPMOST 窗口压着，无主对话框照样能置前
				dir := browseForFolder(0, getSaveDir(), "选择图片接收文件夹")
				if dir == "" {
					return // 用户取消
				}
				if err := applySaveDir(dir); err != nil {
					messageBox("更改接收文件夹失败：\n"+err.Error(), "PhotoBeam")
					return
				}
				mOpen.SetTooltip("打开 " + getSaveDir()) // 菜单提示同步更新
				messageBox("接收文件夹已更改：\n"+getSaveDir(), "PhotoBeam")
			})
		case <-mRePair.ClickedCh:
			clearDevices()
			// [Stage 5 第五轮] 重新配对 = 用户明确要接新设备 → 直接进入待命态
			armPairing(pairArmFirstRun)
			messageBox("已清除全部配对记录。\n"+
				"手机下次连接时将重新进入配对流程。\n\n"+
				"（本机已进入「等待新设备」状态，10 分钟内有效）", "重新配对")
		case <-mPairNew.ClickedCh:
			// [Stage 5 第五轮] 显式进入待命态：只有在这个窗口里才接受新设备的配对请求
			armPairing(pairArmWindow)
			updateTrayTooltip()
			messageBox("已进入「等待新设备」状态（2 分钟内有效）。\n\n"+
				"现在请在手机上点「② 配对电脑」，本机才会弹出配对确认窗。\n"+
				"（这样可以避免同一局域网里别人的 PhotoBeam 误连到本机）", "配对新设备")
		case <-mDiag.ClickedCh:
			// [PC-5] 诊断信息**不再写入剪贴板**（用户已决定），改为写文件
			go goroutineSafe("export-diagnostics", func() {
				path, err := exportDiagnostics()
				if err != nil {
					messageBox("导出诊断信息失败：\n"+err.Error(), "PhotoBeam")
					return
				}
				// 路径可能很长 → 用会自动换行的消息框（弹窗宽度固定，容易被截断）
				messageBox("诊断信息已写入：\n"+path+"\n\n（未写入剪贴板）", "PhotoBeam 诊断信息")
			})
		case <-mUpdate.ClickedCh:
			// [Stage 11] 检查更新：只查版本、只给下载链接，**不自动下载/安装**。
			// 网络失败不是错误（可能在纯局域网环境）→ 如实提示「查不到」，不打扰。
			go goroutineSafe("check-update", func() {
				info := checkForUpdate(appVersion)
				switch {
				case info.Err != nil:
					messageBox("检查更新失败：\n"+info.Err.Error()+
						"\n\n（可能当前网络访问不了 GitHub。PhotoBeam 本身不需要联网——" +
						"数据只在本机与手机之间走局域网。）", "检查更新")
				case info.HasNew:
					msg := "有新版本：v" + info.Latest + "（当前 v" + info.Current + "）"
					if info.Notes != "" {
						msg += "\n\n" + info.Notes
					}
					msg += "\n\n下载地址：\n" + info.PageURL +
						"\n\n（PhotoBeam 不会自动下载或安装，请自行下载后替换 exe 即可。）"
					messageBox(msg, "检查更新")
				default:
					messageBox("当前已是最新版本（v"+info.Current+"）。", "检查更新")
				}
			})
		case <-mFW.ClickedCh:
			ok := addFirewallRulesElevated()
			if ok > 32 {
				messageBox("防火墙规则已重建（按当前程序路径绑定，全部 profile 放行）。", "修复防火墙")
			} else {
				exe, _ := os.Executable()
				messageBox("重建失败或被取消。可手动以管理员身份运行：\n"+
					"netsh advfirewall firewall add rule name=\"PhotoBeam-TCP\" dir=in action=allow protocol=TCP localport=5416-5436 profile=any program=\""+exe+"\"\n"+
					"netsh advfirewall firewall add rule name=\"PhotoBeam-UDP\" dir=in action=allow protocol=UDP localport=5416 profile=any program=\""+exe+"\"", "修复防火墙")
			}
		case <-mAuto.ClickedCh:
			on := !autostartFlag()
			setAutostartFlag(on)
			saveConfig(cfg)
			setAutostart(on)
			syncAutostartCheck(mAuto)
		case <-mSuper.ClickedCh:
			// [Stage 5 第五轮 · L] 崩溃自动重启开关
			on := !supervisorEnabled()
			setSupervisorEnabled(on)
			setMenuChecked(mSuper, on)
			if on {
				startSupervisor() // 立刻拉起一个监护进程
			}
			logf("崩溃后自动重启已%s", onOffText(on))
			messageBox("「崩溃后自动重启」已"+onOffText(on)+"。\n\n"+
				"开启后：主进程异常退出（崩溃/被任务管理器结束）会被隐藏监护进程拉起。\n"+
				"关闭后：退出就退出，不会自己回来。\n"+
				"（用托盘「退出」正常关闭始终不会被拉起）", "PhotoBeam")
		case <-mClip.ClickedCh:
			// [场景D] 剪贴板开关：立即生效（写入路径每次都读 cfg）
			on := !clipboardEnabled()
			setClipboardEnabled(on)
			saveConfig(cfg)
			setMenuChecked(mClip, on)
			mClip.SetTitle("剪贴板同步：" + onOffText(on))
			logf("剪贴板同步已%s", onOffText(on))
			messageBox("剪贴板同步已"+onOffText(on)+"。\n"+
				"（关闭后图片仍然会保存到接收文件夹，只是不再写入剪贴板）", "PhotoBeam")
		case <-mClipSec.ClickedCh:
			// [场景D] 还原秒数：点击循环切换，立即生效
			sec := nextClipSeconds(clipboardSeconds())
			setClipboardSeconds(sec)
			saveConfig(cfg)
			mClipSec.SetTitle(clipSecondsLabel(sec))
			logf("剪贴板自动还原时长改为 %d 秒", sec)
			messageBox(fmt.Sprintf("剪贴板自动还原时长已改为 %d 秒。\n"+
				"（超过这个时间没人复制别的东西，就把剪贴板还回你原来的内容）",
				sec), "PhotoBeam")
		case <-mRestart.ClickedCh:
			restartSelf()
		case <-mQuit.ClickedCh:
			// [Stage 5 第五轮 · L] 标记「主动退出」→ 监护进程不会把它拉回来
			markCleanExit()
			systray.Quit()
		}
	}
}

// onOffText：开关状态的中文文案
func onOffText(on bool) string {
	if on {
		return "开"
	}
	return "关"
}

// setMenuChecked：把托盘勾选项设成指定状态（systray 的 Check/Uncheck 无参）
func setMenuChecked(item *systray.MenuItem, on bool) {
	if on {
		item.Check()
	} else {
		item.Uncheck()
	}
}

// clipSecondsLabel：托盘菜单里「剪贴板还原秒数」的标题
func clipSecondsLabel(sec int) string {
	return fmt.Sprintf("剪贴板还原时长：%d 秒", sec)
}

// clipSecondsSteps：可选的还原时长档位
var clipSecondsSteps = []int{30, 60, 120, 300}

// nextClipSeconds：循环到下一档
func nextClipSeconds(cur int) int {
	for i, s := range clipSecondsSteps {
		if cur == s {
			return clipSecondsSteps[(i+1)%len(clipSecondsSteps)]
		}
	}
	return clipSecondsSteps[0]
}

// restartSelf：重启接收端。
// 关键：**先释放 TCP/UDP 端口**，否则新进程一起来就撞上「端口被占」而弹框退出。
func restartSelf() {
	exe, err := os.Executable()
	if err != nil {
		messageBox("无法定位程序文件：\n"+err.Error(), "PhotoBeam 重启")
		return
	}
	stopTCPServer()
	stopDiscoveryResponder()
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		messageBox("重启失败：\n"+err.Error()+"\n\n请手动双击 PhotoBeam.exe。", "PhotoBeam 重启")
		return
	}
	// [L] 等新进程把 PID 写进交接文件后再退出 —— 否则监护进程会以为「主进程崩了」而重复拉起
	deadline := timeNow().Add(3 * time.Second)
	for timeNow().Before(deadline) {
		if p := readSupervisorPID(); p > 0 && p != os.Getpid() {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	logf("已启动新进程 %s（pid=%d），本进程即将退出", exe, cmd.Process.Pid)
	go func() {
		time.Sleep(600 * time.Millisecond)
		systray.Quit()
		time.Sleep(300 * time.Millisecond)
		os.Exit(0)
	}()
}

func onExit() {}

// updateTrayTooltip：托盘 tooltip 显示当前 TCP 端口、指纹、手机可达 IP，以及**是否在等待新设备**
func updateTrayTooltip() {
	tip := "PhotoBeam 接收器"
	if ip := tooltipIP(); ip != "" {
		tip += " · " + ip
	}
	tip += " · TCP " + fmt.Sprint(tcpPort()) + " · 指纹 " + identity.FP()
	if rem := pairingArmRemaining(); rem > 0 {
		tip += fmt.Sprintf(" · 等待新设备（%d 秒）", rem)
	}
	systray.SetTooltip(tip)
}

// tooltipIP：手机可达的 IP —— **优先选与手机同网段的那个**。
//
// 为什么不能直接取第一个：这台机器上「移动热点 / ICS 桥接」（本地连接* 2，<ICS-IP>）
// 的 IfType 也是以太网，不会被虚拟网卡过滤器排除，取第一个就可能给出手机根本到不了的地址。
// 判据顺序：
//   ① 与**最近一次连上来的对端（手机）同 /24 网段**的那个地址（最准）；
//   ② **有默认网关**的真实网卡（排除 ICS/桥接这类只给别的设备用的网段）；
//   ③ 第一个真实网卡（兜底）。
func tooltipIP() string {
	adapters := pickRealAdapters(queryNetIfaces())
	if len(adapters) == 0 {
		return ""
	}
	// ① 同网段优先
	if peer := lastPeerIP(); peer != "" {
		pfx := peer
		if i := strings.LastIndex(pfx, "."); i > 0 {
			pfx = pfx[:i]
		}
		for _, ni := range adapters {
			for _, ip := range ni.IPv4 {
				if strings.HasPrefix(ip, pfx+".") {
					return ip
				}
			}
		}
	}
	// ② 有默认网关的适配器优先
	for _, ni := range adapters {
		if len(ni.Gateway) > 0 && len(ni.IPv4) > 0 {
			return ni.IPv4[0]
		}
	}
	// ③ 兜底
	for _, ni := range adapters {
		if len(ni.IPv4) > 0 {
			return ni.IPv4[0]
		}
	}
	return ""
}

func openFolder(dir string) {
	go func() {
		explorer := filepath.Join(os.Getenv("WINDIR"), "explorer.exe")
		_ = execOpen(explorer, dir)
	}()
}

// buildDiagnostics：诊断文本（协议 §8 字段 + 网络自检四件套 [PC-7]）
func buildDiagnostics() string {
	var b strings.Builder
	fmt.Fprintf(&b, "PhotoBeam 诊断信息\r\n")
	fmt.Fprintf(&b, "生成时间: %s\r\n", timeNow().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "协议版本: %d\r\n", ProtoVer)
	fmt.Fprintf(&b, "指纹: %s\r\n", identity.FP())
	fmt.Fprintf(&b, "TCP 监听: %d\r\nUDP 发现: %d\r\n", tcpPort(), udpPort()) // [L3]
	fmt.Fprintf(&b, "保存目录: %s\r\n", getSaveDir())
	fmt.Fprintf(&b, "防火墙规则: %s\r\n", firewallRuleState())
	devs := devicesSnapshot()
	fmt.Fprintf(&b, "已配对设备: %d\r\n", len(devs))
	for _, d := range devs {
		fmt.Fprintf(&b, "  - %s (%s) 最近 %s:%d\r\n", d.DevName, d.FP, d.LastIP, d.LastPort)
	}

	// ---- 网络自检四件套（协议 §8:289-292） ----
	fmt.Fprintf(&b, "\r\n---- 网络自检 ----\r\n")
	ips := netAdvertisedIPs()
	if len(ips) == 0 {
		fmt.Fprintf(&b, "对外通告 IP: 未找到（没有带 IPv4 的以太网/无线网卡）\r\n")
	} else {
		fmt.Fprintf(&b, "对外通告 IP（手机可达候选，含网卡名）:\r\n")
		for _, s := range ips {
			fmt.Fprintf(&b, "  - %s\r\n", s)
		}
	}
	gw := netDefaultGateway()
	if gw == "" {
		gw = "未知"
	}
	fmt.Fprintf(&b, "默认网关: %s\r\n", gw)
	fmt.Fprintf(&b, "网络 profile: %s\r\n", netProfile())
	fmt.Fprintf(&b, "防火墙规则路径比对: %s\r\n", firewallPathVerdict())
	fmt.Fprintf(&b, "认证失败统计: %s\r\n", authStatText())

	fmt.Fprintf(&b, "\r\n日志尾部:\r\n")
	if lb, err := os.ReadFile(filepath.Join(appDir(), "logs", "pc.log")); err == nil {
		lines := strings.Split(strings.TrimRight(string(lb), "\r\n"), "\r\n")
		start := len(lines) - 20
		if start < 0 {
			start = 0
		}
		b.WriteString(strings.Join(lines[start:], "\r\n"))
	} else {
		// 文件读不到（首次运行/权限）→ 用内存环形缓冲兜底
		for _, l := range logTail(20) {
			b.WriteString(l)
			b.WriteString("\r\n")
		}
	}
	return b.String()
}

// exportDiagnostics：诊断文本写入 logs\diagnostics-<时间戳>.txt（PC-5）
// **绝不写剪贴板**（用户已明确：诊断信息不再进剪贴板）
func exportDiagnostics() (string, error) {
	dir := filepath.Join(appDir(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "diagnostics-"+timeNow().Format("20060102-150405")+".txt")
	if err := os.WriteFile(path, []byte(buildDiagnostics()), 0o644); err != nil {
		return "", err
	}
	logf("诊断信息已导出: %s", path)
	return path, nil
}

// writeCrashDump：崩溃取证落盘（协议 §8:299）
// 内容 = 退出码 + panic 堆栈 + 最后 200 条日志
func writeCrashDump(r any) {
	dir := filepath.Join(appDir(), "logs")
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "crash-"+timeNow().Format("20060102-150405")+".log")
	exe, _ := os.Executable()
	tail := logTail(logRingMax)
	var b strings.Builder
	fmt.Fprintf(&b, "PhotoBeam 崩溃报告\r\n")
	fmt.Fprintf(&b, "时间: %s\r\n", timeNow().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "退出码: 3\r\n")
	fmt.Fprintf(&b, "panic: %v\r\n", r)
	fmt.Fprintf(&b, "可执行文件: %s\r\n", exe)
	fmt.Fprintf(&b, "\r\n---- 堆栈 ----\r\n")
	b.Write(debug.Stack())
	fmt.Fprintf(&b, "\r\n---- 最后 %d 条日志 ----\r\n", len(tail))
	for _, l := range tail {
		b.WriteString(l)
		b.WriteString("\r\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		logf("崩溃报告写入失败: %v", err)
		return
	}
	logf("崩溃报告已写入: %s", path)
}

func firewallRuleState() string {
	for _, rule := range []string{"PhotoBeam-TCP", "PhotoBeam-UDP"} {
		progs, found := firewallRulePrograms(rule)
		if !found {
			return "未找到（入站可能被拦，请用托盘『修复防火墙规则』）"
		}
		if len(progs) == 0 {
			return "存在（" + rule + "，但未按程序路径绑定，只按端口放行）"
		}
	}
	return "存在（PhotoBeam-TCP / UDP）"
}

// ensureFirewall：防火墙规则的「一次性 UAC 预置」+「每次启动路径自检」。
//
// [M1 修复] 旧实现开头是 `if firewallAttempted() { return }` —— 而 cfg.FWDone
// 一旦预置成功就写进 config.json 且**永远只置 true**，ensureFirewall 又是
// **启动时只调一次** ⇒ 第二次及以后启动，连路径一致性自检都不会执行，
// 「升级/移动 exe 后规则绑旧路径 → 自动重建」在真实使用中永远不会自愈。
// 现在把两件事拆开：
//   · 每次启动都跑路径自检（firewallPathVerdict）；
//   · 只有「从未成功预置过」才走 UAC 预置（避免每次启动弹 UAC 骚扰）；
//   · 已预置过但路径对不上 → 只提示用户去托盘『修复防火墙规则』重建。
func ensureFirewall() {
	verdict := firewallPathVerdict()
	if !strings.Contains(verdict, "未找到") && !strings.Contains(verdict, "不一致") {
		// 规则齐全且按当前 exe 路径绑定 → 无需 UAC
		if !firewallAttempted() {
			setFirewallAttempted(true)
			saveConfig(cfg)
		}
		return
	}
	if firewallAttempted() {
		// 已经预置过一次 → 不再每次启动弹 UAC，只提示用户手动重建。
		logWarn("防火墙规则与当前 exe 不一致: %s", verdict)
		trayWarn("防火墙规则与当前程序路径不一致，手机可能连不上本机。\n" +
			"请从托盘菜单『修复防火墙规则』重建。\n\n" + verdict)
		return
	}
	// [修复] 协议 §8 要求「启动自检规则存在 + 路径一致，失效自动重建」。
	// 旧实现只检查「未找到」：升级/移动 exe 后规则仍绑着旧路径 → 手机连不上，
	// 但自愈逻辑永远不触发（路径比对只在诊断文本里展示给人看）。
	// 现在把「路径不一致」也纳入自动重建条件（verdict 由 firewallPathVerdict 给出，
	// 它对两条规则分别判「未找到 / 不一致（未按程序绑定）/ 不一致（绑的是别的路径）/ 一致」）。
	if r := addFirewallRulesElevated(); r > 32 {
		setFirewallAttempted(true)
		saveConfig(cfg)
		logf("防火墙规则已预置/重建（自检：%s）", verdict)
	} else {
		logf("防火墙规则预置被取消（UAC 拒绝），可稍后从托盘修复")
		trayWarn("防火墙规则未创建（UAC 被取消）。\n手机可能连不上本机。\n可稍后从托盘菜单『修复防火墙规则』重试。")
	}
}

// addFirewallRulesElevated：以管理员权限重建两条入站规则
// 规则按**程序路径**绑定（协议 §8：按程序路径绑定 + 绑定全部 profile）——
// 否则诊断里的「规则路径 vs 当前 exe」永远对不上（端口规则没有 Program 行）
func addFirewallRulesElevated() int {
	prog := ""
	if exe, err := os.Executable(); err == nil && exe != "" {
		prog = ` program="` + exe + `"`
	}
	// 先删同名旧规则再建。
	//
	// 历史版本只 add 不 delete，导致同名规则越积越多：早期留下的「未按程序绑定」
	// 旧规则会让 firewallRulePrograms 读到空路径 → 判不一致 → 又 add 一条，
	// 形成「越修越乱」的正反馈。删干净再建，每次重建后都只剩两条干净的规则。
	//
	// 全部合并进一次 cmd 调用，因为 shellExecuteRunAs 每次都会弹 UAC，
	// 分成四次会让用户连点四个确认框。
	// delete 失败（规则本来就不存在）属正常，用 >nul 2>&1 静默继续。
	script := `netsh advfirewall firewall delete rule name="PhotoBeam-TCP" >nul 2>&1 & ` +
		`netsh advfirewall firewall delete rule name="PhotoBeam-UDP" >nul 2>&1 & ` +
		`netsh advfirewall firewall add rule name="PhotoBeam-TCP" dir=in action=allow protocol=TCP localport=5416-5436 profile=any` + prog + ` & ` +
		`netsh advfirewall firewall add rule name="PhotoBeam-UDP" dir=in action=allow protocol=UDP localport=5416 profile=any` + prog
	return shellExecuteRunAs("cmd.exe", "/c "+script)
}

func setAutostart(on bool) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if on {
		k.SetStringValue("PhotoBeam", exe)
	} else {
		k.DeleteValue("PhotoBeam")
	}
}

func syncAutostartCheck(m *systray.MenuItem) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	v, _, err := k.GetStringValue("PhotoBeam")
	if err == nil && strings.EqualFold(v, exe) {
		m.Check()
	} else {
		m.Uncheck()
	}
}

// ---------- 剪贴板管线自检（--test-clipboard） ----------

func testClipboard(path string) {
	dib, pngData, w, h, err := prepareImageData(path)
	if err != nil {
		logf("FAIL prepareImageData: %v", err)
		os.Exit(1)
	}
	logf("解码 OK: %dx%d dib=%dB png=%dB", w, h, len(dib), len(pngData))

	ok, snapNil := writeClipboardWithRestore(dib, func() []byte { return pngData }, 10, nil)
	logf("写入返回: %v（无主剪贴板不还原=%v）", ok, snapNil)

	// 读回验证：CF_DIB 尺寸 + 排除标记存在
	if r, _, _ := procOpenClipboard.Call(0); r != 0 {
		d, _, _ := procGetClipboardData.Call(cfDIB)
		if d == 0 {
			logf("FAIL: 读回 CF_DIB 为空")
		} else {
			got := globalRead(d)
			if len(got) != len(dib) {
				logf("FAIL: CF_DIB 读回 %dB != 写入 %dB", len(got), len(dib))
			} else {
				logf("CF_DIB 读回一致: %d bytes", len(got))
			}
		}
		for _, name := range []struct {
			f   uint16
			tag string
		}{{fmtCanHistory, "CanIncludeInClipboardHistory"}, {fmtCanUpload, "CanUploadToCloudClipboard"}} {
			d, _, _ := procGetClipboardData.Call(uintptr(name.f))
			if d == 0 {
				logf("FAIL: 缺排除标记 %s", name.tag)
			} else {
				logf("排除标记 OK: %s = %v", name.tag, globalRead(d))
			}
		}
		procCloseClipboard.Call()
	}
	seq1, _, _ := procGetSeqNumber.Call()
	logf("写入后序号: %d（60s/10s 窗口结束前不要动剪贴板）", seq1)

	time.Sleep(11 * time.Second)
	seq2, _, _ := procGetSeqNumber.Call()
	logf("窗口后序号: %d（还原会使序号变化或内容回到原状）", seq2)
	logf("自检完成")
}
