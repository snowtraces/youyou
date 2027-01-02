package tool

// Canonical names for all built-in tool adapters.
//
// Defining them in one place prevents typo bugs and keeps registry lookups,
// security policies, planner heuristics, and task titles in sync.
const (
	FilesystemRead   = "filesystem.read"
	FilesystemList   = "filesystem.list"
	FilesystemSearch = "filesystem.search"
	FilesystemStat   = "filesystem.stat"
	FilesystemWrite  = "filesystem.write"
	FilesystemDelete = "filesystem.delete"

	PowerShellRun = "powershell.run"
	ShellRun      = "shell.run"

	WebSearch = "web.search"
	WebFetch  = "web.fetch"

	MemoryList = "memory.list"
	MemoryRead = "memory.read"
	TaskList   = "task.list"

	ScheduleCreate     = "schedule.create"
	ScheduleList       = "schedule.list"
	ScheduleSetEnabled = "schedule.set_enabled"
	ScheduleDelete     = "schedule.delete"

	CodexDelegate = "codex.delegate"
	DSHDelegate   = "dsh.delegate"

	ComputerListWindows    = "computer.list_windows"
	ComputerInspectTree    = "computer.inspect_tree"
	ComputerScreenshot     = "computer.screenshot"
	ComputerElementAction  = "computer.element_action"
	ComputerClick          = "computer.click"
	ComputerTypeText       = "computer.type_text"
	ComputerKeyCombo       = "computer.key_combo"
	ComputerScroll         = "computer.scroll"
	ComputerActivateWindow = "computer.activate_window"

	BrowserListTargets = "browser.list_targets"
	BrowserAttach      = "browser.attach"
	BrowserLaunch      = "browser.launch"
	BrowserClose       = "browser.close"
	BrowserSnapshot    = "browser.snapshot"
	BrowserScreenshot  = "browser.screenshot"
	BrowserNavigate    = "browser.navigate"
	BrowserClick       = "browser.click"
	BrowserTypeText    = "browser.type_text"
	BrowserScroll      = "browser.scroll"
	BrowserKeyPress    = "browser.key_press"
	BrowserConsole     = "browser.console"
	BrowserNetwork     = "browser.network"
	BrowserEvaluate    = "browser.evaluate"
)
