package studio

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// readAloud is every name and value assistive technology reads in the window.
func readAloud(tt *ui.Tester) []string {
	var read []string
	for _, info := range tt.AccessAll() {
		read = append(read, info.Name, info.Value)
	}
	return read
}

// theSwitch is the one switch with this name.
func theSwitch(t *testing.T, tt *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RoleSwitch, name)
	if !ok {
		t.Fatalf("no switch reads %q (it reads %q)", name, readAloud(tt))
	}
	return info
}

func TestSwitchesReadWhichWayTheyAreSet(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "Settings")
	press(t, tt, "Open the "+settingsPageLabel(t, settingsTabAppearance)+" settings page")
	reveal(t, tt, "Settings body", "Accent lock")
	before := theSwitch(t, tt, "Accent lock").Checked
	if before != model.shell.Settings().PreserveHoneyAccent() {
		t.Fatalf("the accent lock reads %v, the setting is %v", before, !before)
	}
	press(t, tt, "Accent lock")
	tt.Frame()
	if after := theSwitch(t, tt, "Accent lock").Checked; after == before {
		t.Errorf("the accent lock still reads %v after it was switched", after)
	}
}

func TestTheAccountsPageReadsNamesAndNotWhatTheyAre(t *testing.T) {
	const shared = " has no documented setting that keeps two of its sign-ins apart, so it keeps the one sign-in this computer already has."
	agents := accountStubAgents(daemonlink.Account{ID: "acc-1", Agent: "claude", Name: "Work", CreatedAt: fixedNow()})[:1]
	for _, single := range [][3]string{
		{"gemini", "Gemini CLI", "Gemini CLI" + shared},
		{"opencode", "OpenCode", "OpenCode keeps its sign-in in ~/.local/share/opencode, which follows XDG_DATA_HOME, and every program OpenCode runs would inherit that variable too."},
		{"amp", "Amp", "Amp" + shared},
	} {
		agents = append(agents, daemonlink.AccountAgent{
			ID: single[0], DisplayName: single[1], Reason: single[2],
			DefaultAccount: daemonlink.Account{Agent: single[0], Name: defaultAccountFallback}, Accounts: []daemonlink.Account{},
		})
	}
	_, tt, _, _ := openAccountWindow(t, &accountStub{agents: agents})
	openAccountsSettings(t, tt)
	reveal(t, tt, "Settings body", "Agents with one account")

	read := readAloud(tt)
	for _, want := range []string{"Claude Code", defaultAccountFallback, "Work"} {
		if !slices.Contains(read, want) {
			t.Errorf("the page does not read %q: %q", want, read)
		}
	}
	for _, kind := range []string{"Agent name", "Default account name", "Account name"} {
		if slices.Contains(read, kind) {
			t.Errorf("the page reads %q in place of the name", kind)
		}
	}
	if heading, ok := tt.AccessByRole(ui.RoleHeading, "Claude Code"); !ok {
		t.Errorf("no heading for the agent: %+v", heading)
	}

	// Only the agent with a choice has a block; one paragraph is for the rest.
	if _, ok := tt.Find("Accounts of Claude Code"); !ok {
		t.Error("the agent that keeps several accounts has no block")
	}
	for _, single := range agents[1:] {
		if _, ok := tt.Find("Accounts of " + single.DisplayName); ok {
			t.Errorf("%s has a block though there is nothing to choose", single.DisplayName)
		}
	}
	about := 0
	for _, text := range tt.Texts() {
		if strings.Contains(text, "Gemini CLI, OpenCode and Amp keep the one sign-in") {
			about++
		}
		if strings.Contains(text, "XDG_DATA_HOME") || strings.Contains(text, "no documented setting") {
			t.Errorf("the page still shows the long reason: %q", text)
		}
	}
	if about != 1 {
		t.Errorf("the agents with one sign-in are named %d times, want one paragraph: %q", about, tt.Texts())
	}
}

func TestSingleAccountTextKeepsAReasonOfItsOwn(t *testing.T) {
	model, _, _, _ := openAccountWindow(t, &accountStub{})
	got := model.singleAccountText([]daemonlink.AccountAgent{{ID: "new", Reason: "It asks a server which account to use."}})
	if want := "new keeps the one sign-in this computer already has, because it has no documented way to keep two apart. It asks a server which account to use."; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

func TestTheTerminalReadsItsStatus(t *testing.T) {
	fake := newWTFake(t, worktreeDir(t, "project", "root.txt"))
	fake.addSession(daemonlink.Session{ID: "sess-a", Title: "Root session"})
	model, tt := fake.openWindow(t)
	selectWorktreeSession(t, model, "sess-a")
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	term := model.Terminal()
	waitUntil(t, tt, 5*time.Second, func() bool { status, _ := term.Status(); return status == termRunning }, "the shell running")
	tt.Frame()
	_, line := term.Status()
	read := readAloud(tt)
	if line == "" || !slices.Contains(read, line) {
		t.Errorf("the terminal does not read its status %q: %q", line, read)
	}
	if slices.Contains(read, "Terminal status") {
		t.Error("the terminal reads what the text is for in place of the text")
	}
}
