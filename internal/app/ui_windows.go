//go:build windows

package app

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image/png"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
	"github.com/mfreceiver/mihome-controller/internal/config"
	"github.com/mfreceiver/mihome-controller/internal/daemon"
	"github.com/mfreceiver/mihome-controller/internal/instance"
	"github.com/mfreceiver/mihome-controller/internal/portowner"
)

// Options 是托盘程序的运行参数。
type Options struct {
	ConfigPath string
	LogDir     string // 日志目录；空表示不写文件
	Port       int    // 覆盖配置中的监听端口；0 表示以配置为准
	Hidden     bool   // 启动后不显示窗口，只在托盘出现（随系统启动时使用）
	Version    string
}

const windowTitle = "米家 WoL 控制器"

const (
	kindLock = iota
	kindCustom
)

var kindNames = []string{"锁屏", "自定义命令"}

// 页签下标；嗅探页的进入/离开决定引擎是否处于嗅探状态
const (
	tabRules = iota
	tabSettings
	tabSniff
	tabHelp
)

//go:embed icon.png
var iconPNG []byte

type ui struct {
	mw      *walk.MainWindow
	ni      *walk.NotifyIcon
	tabs    *walk.TabWidget
	icon    *walk.Icon
	autoAct *walk.Action

	ruleList  *walk.ListBox
	macEdit   *walk.LineEdit
	kindBox   *walk.ComboBox
	cmdEdit   *walk.LineEdit
	sniffList *walk.ListBox

	portEdit     *walk.LineEdit
	debounceEdit *walk.LineEdit
	timeoutEdit  *walk.LineEdit
	keepDaysEdit *walk.LineEdit
	autoCheck    *walk.CheckBox
	status       *walk.Label

	model          *Model
	d              *daemon.Daemon
	cancel         context.CancelFunc
	done           chan struct{}
	unsubscribe    func()
	rules          []config.Action // 规则列表当前显示的快照
	recentShown    []Recent        // 嗅探列表当前显示的快照
	editing        int             // 编辑区对应规则列表的下标；-1 表示新建
	quitting       atomic.Bool
	refreshPending atomic.Bool
	settlePending  atomic.Bool
	version        string
	fixedPort      bool // 命令行 -listen 指定了端口，设置页里的端口不生效
	trayOK         bool // 托盘图标创建成功；失败时退化为普通窗口
}

// Run 创建托盘程序并阻塞直到用户退出。
func Run(opts Options) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// 先启动引擎：若已有实例在运行，这里会报 ErrAlreadyRunning
	m, d, err := Start(EngineOptions{
		ConfigPath: opts.ConfigPath, LogDir: opts.LogDir, Port: opts.Port,
		PortOwner: portowner.Describe,
	})
	if err != nil {
		if errors.Is(err, instance.ErrAlreadyRunning) {
			walk.MsgBox(nil, windowTitle, "米家 WoL 控制器已经在运行了，请查看任务栏右下角的托盘图标。", walk.MsgBoxIconInformation)
			return nil
		}
		walk.MsgBox(nil, windowTitle, "启动失败：\n"+err.Error(), walk.MsgBoxIconError)
		return err
	}
	defer d.Close()
	d.Logger().Infof("界面启动（版本 %s）", opts.Version)

	icon, err := loadIcon()
	if err != nil {
		walk.MsgBox(nil, windowTitle, "加载图标失败："+err.Error(), walk.MsgBoxIconError)
		return err
	}
	u := &ui{icon: icon, model: m, d: d, editing: -1, version: opts.Version, fixedPort: opts.Port != 0}

	if err := (MainWindow{
		AssignTo: &u.mw,
		Title:    windowTitle + " " + opts.Version,
		Icon:     icon,
		MinSize:  Size{Width: 680, Height: 500},
		Size:     Size{Width: 780, Height: 580},
		Visible:  !opts.Hidden,
		Layout:   VBox{Margins: Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 6},
		Children: []Widget{
			TabWidget{
				AssignTo: &u.tabs,
				Pages: []TabPage{
					{Title: "动作规则", Content: u.rulesPage()},
					{Title: "设置", Content: u.settingsPage()},
					{Title: "嗅探", Content: u.sniffPage()},
					{Title: "使用说明", Content: u.helpPage()},
				},
			},
			Label{AssignTo: &u.status, Text: "正在启动…", EllipsisMode: EllipsisEnd},
		},
	}).Create(); err != nil {
		walk.MsgBox(nil, windowTitle, "创建窗口失败："+err.Error(), walk.MsgBoxIconError)
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.done = make(chan struct{})
	go func() {
		defer close(u.done)
		_ = d.Run(ctx)
	}()

	// 托盘图标：随系统启动时资源管理器可能还没准备好，失败后重试几次；
	// 最终仍失败就以普通窗口方式运行（关闭窗口即退出），而不是静默退出
	if err := u.setupTrayWithRetry(3); err != nil {
		d.Logger().Errorf("创建托盘图标失败: %v", err)
		walk.MsgBox(nil, windowTitle, "创建托盘图标失败："+err.Error()+"\n\n本次将以普通窗口方式运行：关闭窗口即退出程序。", walk.MsgBoxIconWarning)
		u.mw.SetVisible(true)
	}
	u.mw.Closing().Attach(func(canceled *bool, _ walk.CloseReason) {
		if u.quitting.Load() || !u.trayOK {
			return
		}
		*canceled = true
		u.mw.Synchronize(func() {
			if !u.quitting.Load() {
				u.mw.Hide()
			}
		})
	})
	// 最小化按钮：直接隐藏到托盘，窗口不进入图标状态（见 window_windows.go 的说明）
	if u.trayOK {
		if err := interceptMinimize(u.mw.Handle(), func() {
			u.mw.Synchronize(func() {
				if !u.quitting.Load() {
					u.mw.Hide()
				}
			})
		}); err != nil {
			d.Logger().Warnf("拦截最小化按钮失败，改用系统最小化后再隐藏: %v", err)
		}
	}
	// 兜底：「显示桌面」等系统级操作仍会让窗口进入图标状态，这时再隐藏；
	// 其它尺寸变化（还原、拖动边缘）之后补一次布局与整树重绘，避免留下旧尺寸的画面
	u.mw.SizeChanged().Attach(func() {
		if u.quitting.Load() || !u.mw.Visible() {
			return
		}
		if !win.IsIconic(u.mw.Handle()) {
			u.settleSoon()
			return
		}
		if !u.trayOK {
			return
		}
		u.mw.Synchronize(func() {
			if !u.quitting.Load() {
				u.mw.Hide()
			}
		})
	})
	u.tabs.CurrentIndexChanged().Attach(u.tabChanged)
	u.unsubscribe = u.model.Subscribe(u.scheduleRefreshRecent)
	u.d.SetSniff(false)

	u.refreshRules("")
	u.loadSettings()
	u.refreshRecent()
	if on, err := u.model.Autostart(); err != nil {
		walk.MsgBox(u.mw, windowTitle, "读取「随系统启动」状态失败："+err.Error(), walk.MsgBoxIconWarning)
	} else if on {
		_ = u.autoAct.SetChecked(true)
		u.autoCheck.SetChecked(true)
	}
	if d.BindError() != nil {
		// 启动时端口就绑不上：立即提示一次
		u.mw.Synchronize(func() { u.bindFailed(u.effectivePort()) })
	}
	if !opts.Hidden || !u.trayOK {
		u.settleSoon()
	}

	u.mw.Run()
	// 走到这里主窗口已销毁（正常退出流程已停掉引擎）；下面只是兜底
	u.quitting.Store(true)
	u.cancel()
	u.waitEngine(3 * time.Second)
	if u.ni != nil {
		u.ni.Dispose()
	}
	return nil
}

// waitEngine 等引擎退出，最多等 timeout。
func (u *ui) waitEngine(timeout time.Duration) {
	select {
	case <-u.done:
	case <-time.After(timeout):
	}
}

func loadIcon() (*walk.Icon, error) {
	img, err := png.Decode(bytes.NewReader(iconPNG))
	if err != nil {
		return nil, err
	}
	return walk.NewIconFromImage(img)
}

// ---------------------------------------------------------------- 页面

func (u *ui) rulesPage() Widget {
	return Composite{
		Layout: HBox{Margins: Margins{Left: 8, Top: 8, Right: 8, Bottom: 8}, Spacing: 10},
		Children: []Widget{
			Composite{
				Layout: VBox{Spacing: 6, MarginsZero: true},
				Children: []Widget{
					Label{Text: "监听的 MAC → 动作（收到这些 MAC 的唤醒广播时执行）", EllipsisMode: EllipsisEnd},
					ListBox{
						AssignTo:              &u.ruleList,
						Model:                 []string{},
						MinSize:               Size{Height: 220},
						StretchFactor:         1,
						OnCurrentIndexChanged: u.loadSelectedRule,
					},
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 6},
						Children: []Widget{
							PushButton{Text: "新建", OnClicked: func() { u.newRule("") }},
							PushButton{Text: "删除", OnClicked: u.deleteRule},
						},
					},
				},
			},
			GroupBox{
				Title:  "编辑规则",
				Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 10, Top: 14, Right: 10, Bottom: 10}},
				Children: []Widget{
					Label{Text: "MAC 地址", Column: 0, Row: 0},
					LineEdit{AssignTo: &u.macEdit, Column: 1, Row: 0, MinSize: Size{Width: 260},
						CueBanner: "如 AA:BB:CC:DD:EE:01；填 local 表示本机网卡"},
					Label{Text: "动作", Column: 0, Row: 1},
					ComboBox{AssignTo: &u.kindBox, Column: 1, Row: 1, Model: kindNames, CurrentIndex: kindLock,
						OnCurrentIndexChanged: u.kindChanged},
					Label{Text: "自定义命令", Column: 0, Row: 2},
					LineEdit{AssignTo: &u.cmdEdit, Column: 1, Row: 2, Enabled: false,
						CueBanner: "PowerShell 命令，如 Write-Output hi"},
					Label{Text: "保存后立即生效，无需重启。", Column: 0, Row: 3, ColumnSpan: 2},
					HSpacer{Column: 0, ColumnSpan: 2, Row: 4},
					PushButton{Text: "保存规则", Column: 0, Row: 5, OnClicked: u.saveRule},
				},
			},
		},
	}
}

func (u *ui) settingsPage() Widget {
	return Composite{
		Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 12, Top: 12, Right: 12, Bottom: 12}},
		Children: []Widget{
			Label{Text: "监听 UDP 端口", Column: 0, Row: 0},
			LineEdit{AssignTo: &u.portEdit, Column: 1, Row: 0, MinSize: Size{Width: 220}, CueBanner: "7"},
			Label{Text: "去重时间（毫秒）", Column: 0, Row: 1},
			LineEdit{AssignTo: &u.debounceEdit, Column: 1, Row: 1},
			Label{Text: "动作超时（秒）", Column: 0, Row: 2},
			LineEdit{AssignTo: &u.timeoutEdit, Column: 1, Row: 2},
			Label{Text: "日志保留天数（0 = 不清理）", Column: 0, Row: 3},
			LineEdit{AssignTo: &u.keepDaysEdit, Column: 1, Row: 3},
			CheckBox{AssignTo: &u.autoCheck, Column: 0, Row: 4, ColumnSpan: 2,
				Text: "随系统启动（登录后自动在托盘运行，不需要管理员权限）", OnClicked: u.autoClicked},
			HSpacer{Column: 0, Row: 5},
			Composite{
				Column: 1, Row: 5, Layout: HBox{MarginsZero: true, Spacing: 6},
				Children: []Widget{
					PushButton{Text: "保存设置", OnClicked: u.saveSettings},
					PushButton{Text: "打开日志文件夹", OnClicked: u.openLogs},
				},
			},
			Label{Text: "提示：端口被别的程序占用时状态栏会显示占用者；Windows 首次监听时弹出的「允许访问」点允许即可。",
				Column: 0, Row: 6, ColumnSpan: 2, EllipsisMode: EllipsisEnd},
		},
	}
}

func (u *ui) sniffPage() Widget {
	return Composite{
		Layout: VBox{Margins: Margins{Left: 8, Top: 8, Right: 8, Bottom: 8}, Spacing: 6},
		Children: []Widget{
			Label{Text: "进入此页即开始嗅探：列出端口上收到的每个数据包（重复包、不是唤醒包的数据也会列出）。", EllipsisMode: EllipsisEnd},
			Label{Text: "离开此页后停止嗅探，已收到的唤醒包和执行记录会保留。带 MAC 的条目可选中后点「把选中的 MAC 加入规则」。", EllipsisMode: EllipsisEnd},
			ListBox{AssignTo: &u.sniffList, Model: []string{}, StretchFactor: 1},
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 6},
				Children: []Widget{
					PushButton{Text: "把选中的 MAC 加入规则", OnClicked: u.addRecent},
					PushButton{Text: "清空列表", OnClicked: func() { u.model.ClearRecent(); u.refreshRecent() }},
					HSpacer{},
				},
			},
		},
	}
}

func (u *ui) helpPage() Widget {
	return Composite{
		Layout: VBox{Margins: Margins{Left: 8, Top: 8, Right: 8, Bottom: 8}},
		Children: []Widget{
			TextEdit{ReadOnly: true, VScroll: true, Text: helpText, StretchFactor: 1},
		},
	}
}

const helpText = `使用方法

  1. 在「动作规则」页添加规则：填入米家自动化里「网络唤醒」动作所用的 MAC 地址，动作选「锁屏」或填写自定义命令。
  2. 在米家 App 中创建自动化：条件满足时执行「网络唤醒」，目标设备填同一个 MAC。
  3. 米家设备会在局域网内广播唤醒包，运行本程序的电脑收到后立即执行对应动作。

说明

  · 「嗅探」页是一个临时状态：进入该页就开始列出端口上收到的每个数据包（唤醒包、重复包、其它数据）和动作执行记录，离开后停止。
    想确认米家到底发了哪个 MAC：进入「嗅探」页触发一次自动化，选中列表里的条目点「把选中的 MAC 加入规则」。
  · 程序最小化或点关闭按钮后隐藏到任务栏右下角的托盘图标，右键托盘图标可以打开主窗口、设置随系统启动或退出。
  · 规则保存后立即生效；配置文件是程序同目录下的 MacActionConfig.json，也可以直接用文本编辑器修改（保存后自动重新加载）。
  · 「local」规则对所有本机网卡的 MAC 生效；显式写了 MAC 的规则优先。
  · 同一 MAC 在去重时间内只执行一次（米家设备可能连发多个唤醒包）。
  · 自定义命令由 PowerShell 执行，窗口隐藏；脚本退出码非 0 或超时会记录为失败。可以写多行脚本，不支持 using 语句。
  · 日志写在程序同目录的 Log 文件夹下，按天分文件。

常见问题

  · 状态栏提示「端口 N 被 xxx (PID n) 占用」：说明另一个程序已经监听了这个端口（常见的有仍在运行的旧 WoL 脚本如 MI-Controller.ps1，
    或者 Windows 的「简单 TCP/IP 服务」）。在任务管理器里结束它，或在「设置」页换一个端口；程序会每几秒自动重试。
  · 收不到广播：米家设备必须与本电脑在同一网段（无线路由器的访客网络、AP 隔离、VLAN 都会导致收不到）；
    Windows 首次监听时会弹出「允许访问」提示，需要点「允许」；如果电脑有多块网卡，确认与米家设备在同一网段的那块已连接。
  · 米家设备发出的唤醒包用哪个 UDP 端口并不固定：进入「嗅探」页看来源端口；默认监听 7，一直收不到可在「设置」页改成 9 再试。
  · 锁屏只对当前登录的桌面会话生效，程序必须运行在需要锁屏的那个 Windows 账户下。`

// ---------------------------------------------------------------- 窗口状态

// tabChanged 在页签切换时进入/退出嗅探状态，并强制重新布局重绘一次
// （walk 只重排当前页的子树，切换后不重绘容易留下上一页的残影）。
func (u *ui) tabChanged() {
	if u.tabs == nil || u.d == nil {
		return
	}
	u.d.SetSniff(u.tabs.CurrentIndex() == tabSniff)
	u.settleSoon()
}

// settle 强制一次布局并整树重绘。walk 的布局在后台线程计算、容器不擦除背景，
// 托盘还原、页签切换后主动做一次，保证最终画面与当前窗口尺寸一致。
func (u *ui) settle() {
	if u.quitting.Load() || u.mw == nil || u.mw.Handle() == 0 {
		return
	}
	u.mw.RequestLayout()
	redrawAll(u.mw.Handle())
}

// settleSoon 把 settle 排到 UI 线程：合并多次请求，并在 250ms 后再做一次
// （等 walk 自己那一轮布局落地后，用最终尺寸重算一遍）。
func (u *ui) settleSoon() {
	if u.quitting.Load() || !u.settlePending.CompareAndSwap(false, true) {
		return
	}
	u.mw.Synchronize(func() {
		u.settlePending.Store(false)
		u.settle()
		time.AfterFunc(250*time.Millisecond, func() {
			u.mw.Synchronize(u.settle)
		})
	})
}

// ---------------------------------------------------------------- 托盘

// setupTrayWithRetry 创建托盘图标，失败时间隔 1 秒重试，最多 attempts 次。
func (u *ui) setupTrayWithRetry(attempts int) error {
	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			time.Sleep(time.Second)
		}
		if err = u.setupTray(); err == nil {
			u.trayOK = true
			return nil
		}
		if u.ni != nil {
			u.ni.Dispose()
			u.ni = nil
		}
	}
	return err
}

func (u *ui) setupTray() error {
	ni, err := walk.NewNotifyIcon(u.mw)
	if err != nil {
		return err
	}
	u.ni = ni
	if err := ni.SetIcon(u.icon); err != nil {
		return err
	}
	if err := ni.SetToolTip(windowTitle); err != nil {
		return err
	}

	open := walk.NewAction()
	_ = open.SetText("打开主窗口")
	open.Triggered().Attach(u.show)

	u.autoAct = walk.NewAction()
	_ = u.autoAct.SetCheckable(true)
	_ = u.autoAct.SetText("随系统启动")
	u.autoAct.Triggered().Attach(u.autoToggled)

	logs := walk.NewAction()
	_ = logs.SetText("打开日志文件夹")
	_ = logs.SetEnabled(u.model.LogDir() != "")
	logs.Triggered().Attach(u.openLogs)

	exit := walk.NewAction()
	_ = exit.SetText("退出")
	exit.Triggered().Attach(u.quit)

	actions := ni.ContextMenu().Actions()
	for _, a := range []*walk.Action{open, u.autoAct, logs, walk.NewSeparatorAction(), exit} {
		if err := actions.Add(a); err != nil {
			return err
		}
	}
	ni.MouseDown().Attach(func(_, _ int, button walk.MouseButton) {
		if button == walk.LeftButton {
			u.show()
		}
	})
	return ni.SetVisible(true)
}

// show 显示并还原主窗口。
func (u *ui) show() {
	if u.quitting.Load() {
		return
	}
	u.mw.Show()
	if win.IsIconic(u.mw.Handle()) {
		win.ShowWindow(u.mw.Handle(), win.SW_RESTORE)
	}
	win.SetForegroundWindow(u.mw.Handle())
	ow, oh, cw, ch, dpi := windowGeometry(u.mw.Handle())
	u.d.Logger().Infof("主窗口显示：外框 %dx%d，客户区 %dx%d，DPI %d", ow, oh, cw, ch, dpi)
	u.settleSoon()
}

// quit 开始退出流程：先停止接收引擎事件，再在后台等引擎收尾，最后在 UI 线程释放托盘与窗口。
// 期间任何已排队的 UI 回调看到 quitting 后直接返回，不会再碰控件。
func (u *ui) quit() {
	if !u.quitting.CompareAndSwap(false, true) {
		return
	}
	if u.unsubscribe != nil {
		u.unsubscribe()
		u.unsubscribe = nil
	}
	go func() {
		u.cancel()
		u.waitEngine(30 * time.Second)
		u.mw.Synchronize(func() {
			removeMinimizeIntercept(u.mw.Handle())
			if u.ni != nil {
				u.ni.Dispose()
				u.ni = nil
			}
			_ = u.mw.Close()
		})
	}()
}

// ---------------------------------------------------------------- 规则

// refreshRules 重新读取规则表并刷新列表；selectKey 非空时选中该键（12 位 MAC 或 local）对应的规则。
func (u *ui) refreshRules(selectKey string) {
	u.rules = u.model.Rules()
	lines := make([]string, len(u.rules))
	for i, a := range u.rules {
		lines[i] = RuleText(a)
	}
	if err := u.ruleList.SetModel(lines); err != nil {
		u.warn(err.Error())
		return
	}
	if selectKey != "" {
		for i, a := range u.rules {
			if a.Key() == selectKey {
				_ = u.ruleList.SetCurrentIndex(i)
				break
			}
		}
	}
	u.updateStatus()
}

func (u *ui) loadSelectedRule() {
	if u.macEdit == nil || u.kindBox == nil || u.cmdEdit == nil {
		return
	}
	i := u.ruleList.CurrentIndex()
	if i < 0 || i >= len(u.rules) {
		return
	}
	u.editing = i
	a := u.rules[i]
	_ = u.macEdit.SetText(a.MAC)
	if a.Action == config.LockCommand {
		_ = u.kindBox.SetCurrentIndex(kindLock)
		_ = u.cmdEdit.SetText("")
	} else {
		_ = u.kindBox.SetCurrentIndex(kindCustom)
		_ = u.cmdEdit.SetText(a.Action)
	}
}

// newRule 清空编辑区准备新建；mac 可预填（来自「嗅探」列表）。
func (u *ui) newRule(mac string) {
	// walk 的 SetCurrentIndex(-1) 不会真的取消列表高亮（且会触发 CurrentIndexChanged），
	// 所以先直接给列表框发消息取消选择，再同步 walk 的状态
	win.SendMessage(u.ruleList.Handle(), win.LB_SETCURSEL, ^uintptr(0), 0)
	_ = u.ruleList.SetCurrentIndex(-1)
	u.editing = -1
	_ = u.macEdit.SetText(mac)
	_ = u.kindBox.SetCurrentIndex(kindLock)
	_ = u.cmdEdit.SetText("")
	_ = u.tabs.SetCurrentIndex(tabRules)
	_ = u.macEdit.SetFocus()
}

func (u *ui) kindChanged() {
	if u.cmdEdit == nil || u.kindBox == nil {
		return
	}
	u.cmdEdit.SetEnabled(u.kindBox.CurrentIndex() == kindCustom)
}

func (u *ui) saveRule() {
	mac := strings.TrimSpace(u.macEdit.Text())
	action := config.LockCommand
	if u.kindBox.CurrentIndex() == kindCustom {
		action = strings.TrimSpace(u.cmdEdit.Text())
		if action == "" {
			u.warn("请填写自定义命令，或把动作选为「锁屏」。")
			return
		}
	}
	var old config.Action
	if u.editing >= 0 && u.editing < len(u.rules) {
		old = u.rules[u.editing]
	}
	rule, err := u.model.ReplaceRule(old, mac, action)
	if err != nil {
		u.warn(err.Error())
		return
	}
	// 先用新快照刷新列表，再按 MAC 定位刚保存的规则
	u.refreshRules(rule.Key())
	u.editing = u.ruleList.CurrentIndex()
	// 日志只写脱敏摘要：自定义命令里可能带密码、token 等参数
	u.d.Logger().Infof("已保存规则: %s", RuleLogText(rule))
}

func (u *ui) deleteRule() {
	i := u.ruleList.CurrentIndex()
	if i < 0 || i >= len(u.rules) {
		return
	}
	a := u.rules[i]
	if !u.confirm("删除规则", "确定删除这条规则吗？\n\n"+RuleText(a)) {
		return
	}
	if err := u.model.DeleteRule(a.MAC); err != nil {
		u.warn(err.Error())
		return
	}
	u.newRule("")
	u.refreshRules("")
}

func (u *ui) addRecent() {
	i := u.sniffList.CurrentIndex()
	if i < 0 || i >= len(u.recentShown) {
		return
	}
	if mac := u.recentShown[i].MAC; mac != "" {
		u.newRule(PrettyMAC(mac))
	}
}

// ---------------------------------------------------------------- 设置

func (u *ui) loadSettings() {
	cfg := u.model.Config()
	_ = u.portEdit.SetText(fmt.Sprint(cfg.Port))
	_ = u.debounceEdit.SetText(fmt.Sprint(cfg.Debounce.Milliseconds()))
	_ = u.timeoutEdit.SetText(fmt.Sprint(int(cfg.Timeout / time.Second)))
	_ = u.keepDaysEdit.SetText(fmt.Sprint(cfg.KeepDays))
	if on, err := u.model.Autostart(); err == nil {
		u.autoCheck.SetChecked(on)
	}
}

func (u *ui) saveSettings() {
	port, err := ParsePortText(u.portEdit.Text())
	if err != nil {
		u.warn("监听端口：" + err.Error())
		return
	}
	debounce, err := ParseMilliseconds(u.debounceEdit.Text())
	if err != nil {
		u.warn(err.Error())
		return
	}
	timeout, err := ParseSeconds(u.timeoutEdit.Text())
	if err != nil {
		u.warn(err.Error())
		return
	}
	keepDays, err := ParseDays(u.keepDaysEdit.Text())
	if err != nil {
		u.warn(err.Error())
		return
	}
	if err := u.model.SaveSettings(Settings{Port: port, Debounce: debounce, Timeout: timeout, KeepDays: keepDays}); err != nil {
		u.warn("保存失败：" + err.Error())
		return
	}
	u.updateStatus()
	u.d.Logger().Infof("设置已保存: 监听端口 %d", port)
	if u.fixedPort {
		u.warn("端口由命令行 -listen 指定，设置页里的端口不会生效。")
	}
}

func (u *ui) autoClicked() { u.setAutostart(u.autoCheck.Checked(), false) }

func (u *ui) autoToggled() { u.setAutostart(u.autoAct.Checked(), true) }

// setAutostart 应用「随系统启动」开关，并把两个入口（设置页复选框、托盘菜单）同步为实际状态。
func (u *ui) setAutostart(on bool, fromTray bool) {
	err := u.model.SetAutostart(on)
	if err != nil {
		if on {
			u.warn("设置随系统启动失败：" + err.Error())
		} else {
			u.warn("取消随系统启动失败：" + err.Error())
		}
		// 回退到实际状态
		on, _ = u.model.Autostart()
	} else if !fromTray {
		u.d.Logger().Infof("随系统启动: %v", on)
	}
	_ = u.autoAct.SetChecked(on)
	u.autoCheck.SetChecked(on)
}

func (u *ui) openLogs() {
	dir := u.model.LogDir()
	if dir == "" {
		return
	}
	win.ShellExecute(0, nil, syscall.StringToUTF16Ptr(dir), nil, nil, win.SW_SHOWNORMAL)
}

// effectivePort 返回实际在监听的端口；引擎还没绑上端口时用配置里的（命令行 -listen 优先）。
func (u *ui) effectivePort() int {
	if p := u.d.Port(); p > 0 {
		return p
	}
	return u.model.Config().Port
}

// bindFailed 在端口绑定失败时更新状态栏并用托盘气泡提醒用户。
func (u *ui) bindFailed(port int) {
	if u.quitting.Load() {
		return
	}
	u.updateStatus()
	owner := u.d.PortOwner()
	if u.ni != nil {
		msg := fmt.Sprintf("端口 %d 无法监听（可能被其它程序占用）", port)
		if owner != "" {
			msg = fmt.Sprintf("端口 %d 已被 %s 占用", port, owner)
		}
		msg += "\n程序会自动重试。可以在任务管理器中结束占用端口的进程，或在「设置」页换一个端口。"
		_ = u.ni.ShowWarning(windowTitle, msg)
	}
	if strings.Contains(strings.ToLower(owner), "powershell") {
		u.d.Logger().Infof("提示：占用端口的是 PowerShell，可能是仍在运行的 WoL 脚本（如 MI-Controller.ps1）；在任务管理器中结束它，或在「设置」页换一个端口")
	}
}

// ---------------------------------------------------------------- 事件与状态

// scheduleRefreshRecent 合并频繁的事件通知：UI 线程最多排队一次刷新。
func (u *ui) scheduleRefreshRecent() {
	if u.quitting.Load() || !u.refreshPending.CompareAndSwap(false, true) {
		return
	}
	u.mw.Synchronize(func() {
		u.refreshPending.Store(false)
		if u.quitting.Load() {
			return
		}
		u.refreshRecent()
	})
}

func (u *ui) refreshRecent() {
	if u.sniffList == nil {
		return
	}
	u.recentShown = u.model.Recent()
	lines := make([]string, len(u.recentShown))
	for i, r := range u.recentShown {
		lines[i] = r.Text
	}
	_ = u.sniffList.SetModel(lines)
	u.updateStatus()
}

func (u *ui) updateStatus() {
	if u.status == nil {
		return
	}
	text := u.model.StatusText(u.d.Port(), u.effectivePort(), u.d.BindError() != nil, u.d.PortOwner())
	if u.fixedPort {
		text += "（端口由命令行 -listen 指定，设置页里的端口不生效）"
	}
	if u.quitting.Load() {
		text = "正在退出…"
	}
	_ = u.status.SetText(text)
	if u.ni != nil {
		_ = u.ni.SetToolTip(windowTitle + " — " + text)
	}
}

func (u *ui) warn(msg string) {
	walk.MsgBox(u.mw, windowTitle, msg, walk.MsgBoxIconWarning)
}

func (u *ui) confirm(title, msg string) bool {
	return walk.MsgBox(u.mw, title, msg, walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) == int(walk.DlgCmdYes)
}
