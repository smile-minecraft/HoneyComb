package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// accountAskTimeout bounds one ask about the accounts of the agents.
const accountAskTimeout = 20 * time.Second

// accountRemoveTimeout bounds the removal a person confirmed. The daemon
// finishes it even when the window stops waiting: it waits for what still
// runs in the account before the settings folder goes, and that wait is
// longer than accountAskTimeout. A window that gives up says that the outcome
// is unknown and reads the list again, instead of claiming the account is
// still there.
var accountRemoveTimeout = 60 * time.Second

// maxAccountNameBytes is the longest name honeycombd keeps for an added
// account. A longer name is refused here with a message of its own, instead
// of by the daemon in its own words.
const maxAccountNameBytes = 64

// defaultAccountFallback names the default account of an agent when the
// daemon does not give it a name.
const defaultAccountFallback = "Default sign-in"

// accountDraft is what one name field of the accounts section holds while
// the person edits it. An answer lands on the draft it was asked from, so it
// never writes into another account's field, and it clears the field only
// when nothing was typed there since.
type accountDraft struct {
	name *ui.Signal[string]
	err  string
	busy bool
	// asked counts the asks that were sent from this field.
	asked int
	// errShown is the refusal the section scrolled into view. A refusal
	// shows under the field it is about, which a long page can hold below the
	// fold when the person presses the button beside that field, so a new one
	// is scrolled to as it appears.
	errShown string
	// revealLeft counts the frames the refusal is scrolled into view for.
	revealLeft int
}

// removeDraft is the removal of one added account, decided in two steps: the
// question the daemon answers with the conversations that still use the
// account and its settings folder, then the removal the person confirms.
type removeDraft struct {
	busy  bool
	asked int
	// checked reports that the daemon answered the question.
	checked bool
	// sessions are the conversations that still name the account.
	sessions []daemonlink.AccountSession
	// folder is the settings folder of the account.
	folder string
	// deleteFolder is the person's own choice to delete the settings folder
	// with the account. It starts off, so the folder stays unless they say
	// otherwise.
	deleteFolder bool
	err          string
}

// signInDraft is the ask for the sign-in of one added account, kept per
// account so an answer only opens the terminal the person asked for.
type signInDraft struct {
	busy  bool
	asked int
	err   string
}

// accountChoice names the account the next conversation was set to run in.
// The choice belongs to the agent it was made for: another agent runs on its
// own default account. The name last seen for the account is kept so the pick
// can still say which account it is when the list stops holding it.
type accountChoice struct {
	agent string
	id    string
	name  string
}

// accountsState is every agent account the daemon reported, what the settings
// panel holds while the person edits them, and the account picked for the
// next conversation.
type accountsState struct {
	list        daemonlink.AccountList
	loaded      bool
	unsupported bool

	// pickerOpen tracks whether the accounts of a new conversation show.
	pickerOpen *ui.Signal[bool]
	add        map[string]*accountDraft // by agent id
	rename     map[string]*accountDraft // by account id, while editing a name
	editing    map[string]bool          // by account id
	remove     map[string]*removeDraft  // by account id
	signIn     map[string]*signInDraft  // by account id
	// signInAsked counts the asks for a sign-in across all accounts. An
	// answer that arrives after another account was asked for, or after the
	// sign-in was closed, must not put its terminal on screen.
	signInAsked int

	chosen accountChoice
	// notice is the outcome of the last thing the section did.
	notice string
	// noticeReveal asks the section to scroll that outcome into view: a
	// removal is reported after the row it was about is gone, so the line
	// above the list is the only place it shows.
	noticeReveal bool
	// listGen counts the reads of the account list. Each read takes the next
	// number before it asks the daemon: a list replaces the one on screen only
	// when it is newer, however late its answer lands. The counter is atomic
	// because an answer is read from a worker and only its number is compared
	// on the main loop.
	listGen atomic.Uint64
	// listShown is the number of the read whose list is on screen. It lives on
	// the main loop alone.
	listShown uint64
}

// newAccountsState starts an empty accounts section.
func newAccountsState() accountsState {
	return accountsState{
		pickerOpen: ui.NewSignal(false),
		add:        map[string]*accountDraft{},
		rename:     map[string]*accountDraft{},
		editing:    map[string]bool{},
		remove:     map[string]*removeDraft{},
		signIn:     map[string]*signInDraft{},
	}
}

// addDraft is the field the person types a new account name into.
func (m *Model) addDraft(agent string) *accountDraft {
	draft, ok := m.accounts.add[agent]
	if !ok {
		draft = &accountDraft{name: ui.NewSignal("")}
		m.accounts.add[agent] = draft
	}
	return draft
}

// renameDraft is the field the name of one added account is edited in.
func (m *Model) renameDraft(id string) *accountDraft {
	draft, ok := m.accounts.rename[id]
	if !ok {
		draft = &accountDraft{name: ui.NewSignal("")}
		m.accounts.rename[id] = draft
	}
	return draft
}

// removeDraft is the two-step removal of one added account.
func (m *Model) removeDraft(id string) *removeDraft {
	draft, ok := m.accounts.remove[id]
	if !ok {
		draft = &removeDraft{}
		m.accounts.remove[id] = draft
	}
	return draft
}

// signInDraft is the ask for the sign-in of one added account.
func (m *Model) signInDraft(id string) *signInDraft {
	draft, ok := m.accounts.signIn[id]
	if !ok {
		draft = &signInDraft{}
		m.accounts.signIn[id] = draft
	}
	return draft
}

// accountAgent is the report of one coding agent in the account list.
func (m *Model) accountAgent(agent string) (daemonlink.AccountAgent, bool) {
	for _, entry := range m.accounts.list.Agents {
		if entry.ID == agent {
			return entry, true
		}
	}
	return daemonlink.AccountAgent{}, false
}

// accountByID finds one added account and the agent that keeps it.
func (m *Model) accountByID(id string) (daemonlink.Account, daemonlink.AccountAgent, bool) {
	if id == "" {
		return daemonlink.Account{}, daemonlink.AccountAgent{}, false
	}
	for _, entry := range m.accounts.list.Agents {
		for _, account := range entry.Accounts {
			if account.ID == id {
				return account, entry, true
			}
		}
	}
	return daemonlink.Account{}, daemonlink.AccountAgent{}, false
}

// accountDefaultName is the name of the default account of one agent: the
// sign-in this computer already has.
func accountDefaultName(entry daemonlink.AccountAgent) string {
	if name := strings.TrimSpace(entry.DefaultAccount.Name); name != "" {
		return name
	}
	return defaultAccountFallback
}

// applyAccounts takes the agent accounts one snapshot reported, read under
// gen. The snapshot's accounts are older than the list on screen when a newer
// read was answered in the meantime, and then they do not replace it.
func (m *Model) applyAccounts(snap daemonlink.Snapshot, gen uint64) {
	if gen <= m.accounts.listShown {
		return
	}
	m.accounts.listShown = gen
	if slices.Contains(snap.Missing, "accounts") {
		m.accounts.unsupported = true
		m.accounts.loaded = true
		return
	}
	m.accounts.unsupported = false
	m.setAccounts(snap.Accounts)
}

// beginAccountsRead takes the number of one read of the account list, before
// the read asks the daemon, so the answer is placed by when its read began.
func (m *Model) beginAccountsRead() uint64 {
	return m.accounts.listGen.Add(1)
}

// setAccounts replaces the listed accounts, dropping the drafts, editing and
// picks of accounts the daemon no longer lists, so what the person typed for
// one account never shows on another.
func (m *Model) setAccounts(list daemonlink.AccountList) {
	m.accounts.list = list
	m.accounts.loaded = true
	present := map[string]bool{}
	for _, entry := range list.Agents {
		for _, account := range entry.Accounts {
			present[account.ID] = true
		}
	}
	for id := range m.accounts.rename {
		if !present[id] {
			delete(m.accounts.rename, id)
		}
	}
	for id := range m.accounts.editing {
		if !present[id] {
			delete(m.accounts.editing, id)
		}
	}
	for id, draft := range m.accounts.remove {
		// A removal that is out keeps its place: the daemon publishes the
		// change before it answers, so this list may already be the state
		// after the removal while its answer, the folder it kept and the
		// reason the folder could not go, is still on its way.
		if !present[id] && !draft.busy {
			delete(m.accounts.remove, id)
		}
	}
	for id := range m.accounts.signIn {
		if !present[id] {
			delete(m.accounts.signIn, id)
		}
	}
	// The pick of a new conversation stays when the list stops holding its
	// account: it is marked removed and sending waits for another pick, so a
	// message never quietly goes out in the default account instead. While
	// the account is still listed, its latest name is kept with the pick.
	if id := m.accounts.chosen.id; id != "" && present[id] {
		for _, entry := range list.Agents {
			for _, account := range entry.Accounts {
				if account.ID == id {
					m.accounts.chosen.name = account.Name
				}
			}
		}
	}
}

// reloadAccounts reads every coding agent and the accounts kept for it again,
// so a change the window just made, or a daemon that came back, shows its
// list.
func (m *Model) reloadAccounts() {
	link := m.live.link
	if link == nil {
		return
	}
	gen := m.beginAccountsRead()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		list, err := link.Accounts(ctx)
		if err != nil {
			if daemonlink.IsMethodNotFound(err) {
				return func() {
					if gen <= m.accounts.listShown {
						// A newer read is on screen: this one is older than it.
						return
					}
					m.accounts.listShown = gen
					m.accounts.unsupported = true
					m.accounts.loaded = true
					m.refresh()
				}
			}
			return nil
		}
		return func() {
			if gen <= m.accounts.listShown {
				return
			}
			m.accounts.listShown = gen
			m.accounts.unsupported = false
			m.setAccounts(list)
			m.refresh()
		}
	})
}

// addAccountToList puts one added account into the list the window read, so
// its row shows before the daemon's event rereads the list.
func (m *Model) addAccountToList(agent string, account daemonlink.Account) {
	for i := range m.accounts.list.Agents {
		entry := &m.accounts.list.Agents[i]
		if entry.ID != agent {
			continue
		}
		for _, kept := range entry.Accounts {
			if kept.ID == account.ID {
				return
			}
		}
		entry.Accounts = append(entry.Accounts, account)
		return
	}
}

// renameAccountInList gives one account in the list the window read its new
// name, so its row shows the name before the daemon's event rereads it.
func (m *Model) renameAccountInList(id, name string) {
	for i := range m.accounts.list.Agents {
		for j := range m.accounts.list.Agents[i].Accounts {
			if m.accounts.list.Agents[i].Accounts[j].ID == id {
				m.accounts.list.Agents[i].Accounts[j].Name = name
			}
		}
	}
	if m.accounts.chosen.id == id {
		m.accounts.chosen.name = name
	}
}

// removeAccountFromList drops one added account from the list the window
// read and forgets everything the window held about it.
func (m *Model) removeAccountFromList(id string) {
	for i := range m.accounts.list.Agents {
		kept := m.accounts.list.Agents[i].Accounts[:0]
		for _, account := range m.accounts.list.Agents[i].Accounts {
			if account.ID != id {
				kept = append(kept, account)
			}
		}
		m.accounts.list.Agents[i].Accounts = kept
	}
	delete(m.accounts.rename, id)
	delete(m.accounts.editing, id)
	delete(m.accounts.remove, id)
	delete(m.accounts.signIn, id)
	// The pick of a new conversation that held this account stays, with the
	// name it had, so the conversation marks it removed instead of quietly
	// running in the default account.
}

// revealRefusal scrolls a refusal into view as it appears: the person pressed
// the button beside the field it is about, and a long page may hold that line
// below the fold, where nothing would seem to have happened.
func (m *Model) revealRefusal(draft *accountDraft, refused ui.Element) {
	if draft.errShown != draft.err {
		draft.errShown = draft.err
		draft.revealLeft = refusalRevealFrames
	}
	if draft.revealLeft <= 0 {
		return
	}
	draft.revealLeft--
	refused.ScrollIntoView(ui.ScrollIntoViewOptions{})
	// The line the refusal wraps into is measured as the page is laid out with
	// it, and a machine whose letters are taller wraps it into more lines than
	// the page had when the scroll was asked for: the last line of the refusal
	// then sits under the fold. The page is laid out again and the refusal
	// scrolled to once more, for a few frames.
	spent := false
	ui.AfterFrame(func() {
		if spent || draft.revealLeft <= 0 {
			return
		}
		spent = true
		m.refresh()
	})
}

// refusalRevealFrames is how many frames a new refusal is scrolled into view
// for: the first ask and the asks that follow the page being laid out with it.
const refusalRevealFrames = 3

// accountNameProblem says what is wrong with a name for an added account of
// an agent, or "" when the name can be sent. The daemon refuses an empty name
// and a name longer than it keeps; a second account with the name another one
// of the agent already has would only make the two indistinguishable in the
// window, so that is refused here too. The default account's name is refused
// for a new account and for a rename alike: an added account under that name
// could not be told apart from the sign-in the computer already has.
// exceptID is the account the name is being given to, empty when a new
// account is being named.
func (m *Model) accountNameProblem(agent, exceptID, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return m.t("Enter a name for the account.")
	}
	if len(name) > maxAccountNameBytes {
		return m.tf("An account name can be at most %d bytes long.", maxAccountNameBytes)
	}
	entry, ok := m.accountAgent(agent)
	if !ok {
		return ""
	}
	if def := accountDefaultName(entry); strings.EqualFold(def, name) {
		return m.tf("The default account of this agent is called %q. Pick another name.", def)
	}
	for _, account := range entry.Accounts {
		if account.ID != exceptID && strings.EqualFold(strings.TrimSpace(account.Name), name) {
			return m.tf("This agent already has an account called %q.", name)
		}
	}
	return ""
}

// addAccount sends one new account of an agent with the name typed into its
// row. A refusal keeps the typed name and says why; the name that was sent is
// cleared only when nothing was typed since.
func (m *Model) addAccount(agent string) {
	draft := m.addDraft(agent)
	if draft.busy {
		return
	}
	entry, ok := m.accountAgent(agent)
	if !ok || !entry.Supported {
		draft.err = m.t("This agent does not keep accounts.")
		m.refresh()
		return
	}
	name := strings.TrimSpace(draft.name.Peek())
	if problem := m.accountNameProblem(agent, "", name); problem != "" {
		draft.err = problem
		m.refresh()
		return
	}
	link := m.live.link
	if link == nil {
		draft.err = m.t("The background service is not running, so no account was added.")
		m.refresh()
		return
	}
	typed := draft.name.Peek()
	draft.busy, draft.err = true, ""
	draft.asked++
	asked := draft.asked
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), accountAskTimeout)
		defer cancel()
		account, err := link.AddAccount(ctx, daemonlink.AccountAdd{Agent: agent, Name: name})
		return func() {
			if m.accounts.add[agent] != draft || draft.asked != asked {
				return
			}
			draft.busy = false
			if err != nil {
				draft.err = m.tf("Could not add the account: %s", reason(err))
				m.refresh()
				return
			}
			if draft.name.Peek() == typed {
				draft.name.Set("")
			}
			m.addAccountToList(agent, account)
			m.accounts.notice = m.tf("Added the account %q.", account.Name)
			m.refresh()
			m.reloadAccounts()
		}
	})
}

// startRename opens the name of one added account for editing, with its name
// in the field.
func (m *Model) startRename(id string) {
	account, _, ok := m.accountByID(id)
	if !ok || m.accounts.editing[id] {
		return
	}
	draft := m.renameDraft(id)
	draft.name.Set(account.Name)
	draft.err = ""
	draft.busy = false
	m.accounts.editing[id] = true
	m.refresh()
}

// cancelRename stops editing a name and forgets what was typed. A rename
// already on its way to the daemon stays: dropping it would leave the field
// gone and the answer with nowhere to land, so the ask's result is waited for.
func (m *Model) cancelRename(id string) {
	if draft := m.accounts.rename[id]; draft != nil && draft.busy {
		return
	}
	delete(m.accounts.editing, id)
	delete(m.accounts.rename, id)
	m.refresh()
}

// saveRename sends the name typed for one added account. A refusal keeps the
// typed name and says why; a name typed after the ask was sent stays in the
// field, so only what was sent leaves it.
func (m *Model) saveRename(id string) {
	draft := m.renameDraft(id)
	if draft.busy {
		return
	}
	account, _, ok := m.accountByID(id)
	if !ok {
		delete(m.accounts.editing, id)
		delete(m.accounts.rename, id)
		m.refresh()
		return
	}
	name := strings.TrimSpace(draft.name.Peek())
	if name == account.Name {
		delete(m.accounts.editing, id)
		delete(m.accounts.rename, id)
		m.refresh()
		return
	}
	if problem := m.accountNameProblem(account.Agent, id, name); problem != "" {
		draft.err = problem
		m.refresh()
		return
	}
	link := m.live.link
	if link == nil {
		draft.err = m.t("The background service is not running, so the account keeps its name.")
		m.refresh()
		return
	}
	typed := draft.name.Peek()
	draft.busy, draft.err = true, ""
	draft.asked++
	asked := draft.asked
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), accountAskTimeout)
		defer cancel()
		updated, err := link.RenameAccount(ctx, daemonlink.AccountRename{ID: id, Name: name})
		return func() {
			if m.accounts.rename[id] != draft || draft.asked != asked {
				return
			}
			draft.busy = false
			if err != nil {
				draft.err = m.tf("Could not rename the account: %s", reason(err))
				m.refresh()
				return
			}
			m.renameAccountInList(id, updated.Name)
			if draft.name.Peek() == typed {
				delete(m.accounts.editing, id)
				delete(m.accounts.rename, id)
			}
			m.accounts.notice = m.tf("Renamed the account to %q.", updated.Name)
			m.refresh()
			m.reloadAccounts()
		}
	})
}

// askRemoveAccount asks the daemon about one added account without removing
// it: the answer names the conversations that still use it and where its
// settings folder is, which is what the person decides the removal on.
func (m *Model) askRemoveAccount(id string) {
	draft := m.removeDraft(id)
	if draft.busy {
		return
	}
	if _, _, ok := m.accountByID(id); !ok {
		delete(m.accounts.remove, id)
		m.refresh()
		return
	}
	link := m.live.link
	if link == nil {
		draft.err = m.t("The background service is not running, so nothing was checked.")
		m.refresh()
		return
	}
	draft.busy, draft.err = true, ""
	draft.asked++
	asked := draft.asked
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), accountAskTimeout)
		defer cancel()
		result, err := link.RemoveAccount(ctx, daemonlink.AccountRemove{ID: id})
		return func() {
			if m.accounts.remove[id] != draft || draft.asked != asked {
				return
			}
			draft.busy = false
			if err != nil {
				draft.err = m.tf("Could not check the account: %s", reason(err))
				m.refresh()
				return
			}
			draft.checked = true
			draft.sessions = result.Sessions
			draft.folder = result.Folder
			draft.deleteFolder = false
			m.refresh()
		}
	})
}

// cancelRemoveAccount closes the removal of one added account without
// removing anything. A confirmed removal already on its way to the daemon
// stays: the daemon finishes it whether the window keeps the confirmation or
// not, so the window keeps waiting for the answer that says what became of it.
func (m *Model) cancelRemoveAccount(id string) {
	if draft := m.accounts.remove[id]; draft != nil && draft.busy {
		return
	}
	delete(m.accounts.remove, id)
	m.refresh()
}

// toggleDeleteFolder flips the person's own choice to delete the settings
// folder with the account. It starts off, so keeping the folder is what
// happens unless they say otherwise.
func (m *Model) toggleDeleteFolder(id string) {
	draft := m.accounts.remove[id]
	if draft == nil || !draft.checked || draft.busy {
		return
	}
	draft.deleteFolder = !draft.deleteFolder
	m.refresh()
}

// confirmRemoveAccount removes one added account the person confirmed. The
// settings folder is deleted only when they chose it; an error deleting the
// folder is shown with the account gone either way.
func (m *Model) confirmRemoveAccount(id string) {
	draft := m.accounts.remove[id]
	if draft == nil || draft.busy || !draft.checked {
		return
	}
	account, _, ok := m.accountByID(id)
	if !ok {
		delete(m.accounts.remove, id)
		m.refresh()
		return
	}
	link := m.live.link
	if link == nil {
		draft.err = m.t("The background service is not running, so the account was not removed.")
		m.refresh()
		return
	}
	deleteFolder := draft.deleteFolder
	draft.busy, draft.err = true, ""
	draft.asked++
	asked := draft.asked
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), accountRemoveTimeout)
		defer cancel()
		result, err := link.RemoveAccount(ctx, daemonlink.AccountRemove{ID: id, Confirm: true, DeleteFolder: deleteFolder})
		return func() {
			if m.accounts.remove[id] != draft || draft.asked != asked {
				return
			}
			draft.busy = false
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					// The daemon finishes a confirmed removal even when the
					// window stops waiting for it, so the window may neither
					// say the account is gone nor that it is there: it reads
					// the list and says that the outcome is unknown.
					delete(m.accounts.remove, id)
					m.accounts.notice = m.tf("The removal of the account %q took longer than the window waits for its answer, so whether it is gone is unknown. The accounts below are what the daemon reports now.", account.Name)
					m.accounts.noticeReveal = true
					m.refresh()
					m.reloadAccounts()
					return
				}
				draft.err = m.tf("Could not remove the account: %s", reason(err))
				m.refresh()
				return
			}
			m.removeAccountFromList(id)
			m.accounts.notice = m.removalNotice(account.Name, result)
			m.accounts.noticeReveal = true
			m.refresh()
			m.reloadAccounts()
		}
	})
}

// removalNotice words what became of the settings folder of a removed
// account: whether it went with the account, where it stays, or why it could
// not go.
func (m *Model) removalNotice(name string, result daemonlink.AccountRemoveResult) string {
	switch {
	case result.FolderError != "":
		reason := strings.TrimSpace(result.FolderError)
		if reason != "" && !strings.HasSuffix(reason, ".") && !strings.HasSuffix(reason, "!") && !strings.HasSuffix(reason, "?") {
			reason += "."
		}
		notice := m.tf("Removed the account %q. Its settings folder could not be deleted: %s", name, reason)
		if folder := strings.TrimSpace(result.Folder); folder != "" {
			notice += " " + m.tf("The folder is still at %s.", folder)
		}
		return notice
	case result.FolderRemoved:
		return m.tf("Removed the account %q and deleted its settings folder.", name)
	case result.Folder != "":
		return m.tf("Removed the account %q. Its settings folder stays at %s.", name, result.Folder)
	default:
		return m.tf("Removed the account %q. Its settings folder stays where it was.", name)
	}
}

// signInAccount asks how one added account signs in and opens that sign-in
// in the deck's terminal panel. The terminal the person already uses stays
// open; the panel shows it again once the sign-in ends.
func (m *Model) signInAccount(id string) {
	draft := m.signInDraft(id)
	if draft.busy {
		return
	}
	if _, _, ok := m.accountByID(id); !ok {
		delete(m.accounts.signIn, id)
		m.refresh()
		return
	}
	if m.signIn != nil && m.signIn.account == id {
		return
	}
	link := m.live.link
	if link == nil {
		draft.err = m.t("The background service is not running, so the sign-in did not open.")
		m.refresh()
		return
	}
	draft.busy, draft.err = true, ""
	m.accounts.signInAsked++
	asked := m.accounts.signInAsked
	draft.asked = asked
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), accountAskTimeout)
		defer cancel()
		login, err := link.AccountLogin(ctx, id)
		return func() {
			if m.accounts.signIn[id] != draft || draft.asked != asked {
				return
			}
			draft.busy = false
			if err != nil {
				draft.err = m.tf("Could not start the sign-in: %s", reason(err))
				m.refresh()
				return
			}
			if asked != m.accounts.signInAsked {
				// Another account's sign-in was asked for, or the sign-in was
				// closed, while this answer was on its way: it settles only
				// its own draft and leaves the panel as the person left it.
				return
			}
			m.openSignIn(login)
		}
	})
}

// signInSession is the terminal of the sign-in of one added account while
// the deck's terminal panel shows it.
type signInSession struct {
	term    *terminalSession
	account string
	agent   string
	name    string
	hint    string
}

// title names the sign-in on the terminal panel and the account it is for.
func (s *signInSession) title() string {
	label := "Sign in"
	if s.agent != "" {
		label += " to " + s.agent
	}
	if s.name != "" {
		label += " in the account " + fmt.Sprintf("%q", s.name)
	}
	return label
}

// openSignIn opens the sign-in of one added account in a terminal of its
// own and shows it in the deck's terminal panel. The terminal the person uses
// is not closed or replaced: it is back in the panel when the sign-in ends.
func (m *Model) openSignIn(login daemonlink.AccountLogin) {
	if login.AccountID == "" {
		return
	}
	if m.signIn != nil {
		if m.signIn.account == login.AccountID {
			m.refresh()
			return
		}
		// Another account's sign-in was open: it is this account's now.
		m.closeSignIn()
	}
	term := newTerminal(m)
	signIn := &signInSession{
		term:    term,
		account: login.AccountID,
		agent:   m.agentTitle(login.Agent),
		name:    login.AccountName,
		hint:    login.Hint,
	}
	m.signIn = signIn
	term.startAccount(login.AccountID, func(code int) { m.endSignIn(term, code) })
	m.act(func() error {
		m.shell.CloseSettings()
		_, err := m.shell.Deck().OpenSurface(deck.SurfaceIDTerminal)
		return err
	})
	m.refresh()
}

// endSignIn takes in a sign-in whose process ended with code. A sign-in that
// ended well leaves the panel showing the terminal the person uses again; one
// that ended with anything else stays, with the code it ended with, so the
// reason can be read and the sign-in tried again.
func (m *Model) endSignIn(term *terminalSession, code int) {
	m.async(func() func() {
		return func() {
			if m.signIn == nil || m.signIn.term != term {
				return
			}
			if code != 0 {
				m.refresh()
				return
			}
			m.signIn = nil
			m.refresh()
		}
	})
}

// retrySignIn starts the sign-in of the account on screen again, after the
// last one ended or could not open.
func (m *Model) retrySignIn(signIn *signInSession) {
	if signIn == nil || m.signIn != signIn {
		return
	}
	term := signIn.term
	term.close()
	term.setStatus(termIdle, "")
	term.startAccount(signIn.account, func(code int) { m.endSignIn(term, code) })
	m.refresh()
}

// closeSignIn closes the sign-in terminal and puts the terminal panel back on
// the terminal the person uses.
func (m *Model) closeSignIn() {
	// A sign-in answer still on its way must not open the panel that was
	// just closed.
	m.accounts.signInAsked++
	signIn := m.signIn
	if signIn == nil {
		return
	}
	m.signIn = nil
	signIn.term.close()
	m.refresh()
}

// chosenAccountRemoved reports whether the account picked for the next
// conversation of an agent is one the loaded list no longer holds. An
// unloaded, unsupported or missing list cannot tell, and then the pick is
// left as it is.
func (m *Model) chosenAccountRemoved(agent string) bool {
	id := m.accounts.chosen.id
	if id == "" || m.accounts.chosen.agent != agent {
		return false
	}
	if !m.accounts.loaded || m.accounts.unsupported {
		return false
	}
	entry, ok := m.accountAgent(agent)
	if !ok || !entry.Supported {
		return false
	}
	for _, account := range entry.Accounts {
		if account.ID == id {
			return false
		}
	}
	return true
}

// chosenAccountName is what the pick of the next conversation of an agent is
// called: the account's name in the list, or the name it had when the list no
// longer holds it.
func (m *Model) chosenAccountName(entry daemonlink.AccountAgent) string {
	id := m.accounts.chosen.id
	if id == "" {
		return accountDefaultName(entry)
	}
	for _, account := range entry.Accounts {
		if account.ID == id {
			return account.Name
		}
	}
	if name := strings.TrimSpace(m.accounts.chosen.name); name != "" {
		return name
	}
	return id
}

// newAccount is the added account the next conversation of the agent in use
// runs in. Empty is the default account of the agent. The pick is reported
// even when the list no longer holds it: sending such a conversation is held
// back until another account is picked, never sent in the default account.
func (m *Model) newAccount() string {
	next := m.nextAgent()
	if next.ID == "" || m.accounts.chosen.agent != next.ID {
		return ""
	}
	return m.accounts.chosen.id
}

// chooseAccount picks the account the next conversation of an agent runs in.
func (m *Model) chooseAccount(agent, id string) {
	choice := accountChoice{agent: agent, id: id}
	if id != "" {
		if account, _, ok := m.accountByID(id); ok {
			choice.name = account.Name
		}
	}
	m.accounts.chosen = choice
	m.refresh()
}

// sessionAccount names the account a conversation runs in. It reports
// removed when the account list no longer holds the account the conversation
// names: the daemon refuses the next message of such a conversation.
func (m *Model) sessionAccount(record daemonlink.Session) (string, bool) {
	if !m.accounts.loaded || m.accounts.unsupported {
		return "", false
	}
	entry, ok := m.accountAgent(record.Agent)
	if !ok {
		return "", false
	}
	if record.Account == "" {
		return accountDefaultName(entry), false
	}
	for _, account := range entry.Accounts {
		if account.ID == record.Account {
			return account.Name, false
		}
	}
	return "", true
}

// agentKeepsAccounts reports whether an agent has accounts added for it. The
// default sign-in is worth naming only when another account could have been
// picked instead.
func (m *Model) agentKeepsAccounts(agent string) bool {
	entry, ok := m.accountAgent(agent)
	return ok && len(entry.Accounts) > 0
}

// sessionAccountRemoved reports whether the selected conversation names an
// account the daemon no longer lists, which its next message is refused for.
func (m *Model) sessionAccountRemoved() bool {
	session, ok := m.selectedSession()
	if !ok {
		return false
	}
	for _, record := range m.Snapshot().Sessions {
		if record.ID == session.ID && record.Agent != "" {
			_, removed := m.sessionAccount(record)
			return removed
		}
	}
	return false
}

// nextAccountRemoved reports whether a new conversation is set to run in an
// account the daemon no longer lists, which holds its next message back until
// another account is picked.
func (m *Model) nextAccountRemoved() bool {
	if _, ok := m.selectedSession(); ok {
		return false
	}
	next := m.nextAgent()
	if next.ID == "" {
		return false
	}
	return m.chosenAccountRemoved(next.ID)
}

// ---------------------------------------------------------------------------
// Settings: the "Agent accounts" block

// accountsSection draws every coding agent with the accounts kept for it and
// the controls that add, rename, remove and sign in to them.
func (m *Model) accountsSection() {
	m.rev.Get()
	if m.accounts.unsupported {
		m.settingsHint("This background service does not keep agent accounts yet. Update the background service to add accounts.")
		return
	}
	if !m.accounts.loaded {
		m.settingsHint("The accounts show here once the background service runs.")
		return
	}
	if m.accounts.notice != "" {
		notice := captioned("Accounts notice", func() {
			ui.Text(m.accounts.notice).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
		})
		if m.accounts.noticeReveal {
			m.accounts.noticeReveal = false
			notice.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	}
	if len(m.accounts.list.Agents) == 0 {
		m.settingsHint("The background service reports no coding agent.")
		return
	}
	m.settingsCard("Agent accounts", func() {
		ui.Column().Style(s.Gap(14)).Children(func() {
			var single []daemonlink.AccountAgent
			for _, entry := range m.accounts.list.Agents {
				if entry.Supported {
					m.accountAgentBlock(entry)
				} else {
					single = append(single, entry)
				}
			}
			m.singleAccountAgents(single)
		})
	})
}

// accountAgentName is what the window calls one agent of the account list.
func accountAgentName(entry daemonlink.AccountAgent) string {
	if entry.DisplayName != "" {
		return entry.DisplayName
	}
	return entry.ID
}

// commonAccountRefusal is the part of a reason that every agent without a
// documented setting shares. The paragraph about them says it once for all.
const commonAccountRefusal = "no documented setting that keeps two of its sign-ins apart"

// accountRefusalNotes puts the longer reasons the background service gives for
// single agents in a sentence.
var accountRefusalNotes = map[string]string{
	"opencode": "OpenCode shares its sign-in folder with the programs it runs.",
}

// singleAccountText says once for all the agents that keep one sign-in which
// ones they are, and why.
func (m *Model) singleAccountText(agents []daemonlink.AccountAgent) string {
	names := make([]string, 0, len(agents))
	var notes []string
	for _, entry := range agents {
		names = append(names, accountAgentName(entry))
		if note, ok := accountRefusalNotes[entry.ID]; ok {
			notes = append(notes, m.t(note))
		} else if reason := strings.TrimSpace(entry.Reason); reason != "" && !strings.Contains(reason, commonAccountRefusal) {
			notes = append(notes, reason)
		}
	}
	text := m.tf("%s keeps the one sign-in this computer already has, because it has no documented way to keep two apart.", names[0])
	if last := len(names) - 1; last > 0 {
		text = m.tf("%s and %s keep the one sign-in this computer already has, because they have no documented way to keep two apart.", strings.Join(names[:last], ", "), names[last])
	}
	return strings.Join(append([]string{text}, notes...), " ")
}

// singleAccountAgents draws the agents that keep one sign-in, all in one
// paragraph: there is nothing to do for any of them.
func (m *Model) singleAccountAgents(agents []daemonlink.AccountAgent) {
	if len(agents) == 0 {
		return
	}
	captioned("Agents with one account", func() {
		ui.Text(m.tDyn("Agents with one account")).Role(ui.RoleHeading).Level(3).Style(m.uiText(13, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
		m.settingsHint(m.singleAccountText(agents))
	}).Style(s.Gap(6))
}

// accountAgentBlock draws the accounts of one coding agent that keeps several.
func (m *Model) accountAgentBlock(entry daemonlink.AccountAgent) {
	name := accountAgentName(entry)
	ui.Column().Label("Accounts of " + name).Style(s.Gap(6)).Children(func() {
		ui.Text(name).Role(ui.RoleHeading).Level(3).Style(m.uiText(13, s.FontWeight(s.Semibold)), s.TextColor(m.tok("textPrimary")))
		ui.Column().Label("Default account of "+name).Style(s.Gap(2), s.Padding(0, 4)).Children(func() {
			ui.Row().Label("Default account of "+name).Tooltip(m.tDyn("The sign-in this computer already has.")).Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(m.tDyn(accountDefaultName(entry))).Style(m.uiText(13, s.SingleLine(true), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")))
				ui.Text(m.tDyn("Default account")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			})
			ui.Text(m.tDyn("The default account keeps the sign-in folder this computer already has. HoneyComb never writes to that folder: MCP servers reach the account by a dynamic injection at launch.")).Style(
				m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")),
			)
		})
		for _, account := range entry.Accounts {
			m.accountRow(account)
		}
		m.addAccountRow(entry)
	})
}

// accountRow draws one added account with its name field, its buttons and
// whatever it holds while the person edits it.
func (m *Model) accountRow(account daemonlink.Account) {
	ui.Column().Label("Account "+account.Name).Style(s.Gap(6), s.Padding(0, 4)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			if m.accounts.editing[account.ID] {
				draft := m.renameDraft(account.ID)
				ui.TextInput(draft.name).Placeholder(m.tDyn("Account name")).Label("New name for "+account.Name).Style(s.Grow(1), s.MinWidth(0))
				m.textButtonDyn(m.tDyn("Save"), func() bool { return false }, func() {
					m.saveRename(account.ID)
				}).Label("Save the name of " + account.Name).Disabled(draft.busy)
				m.textButtonDyn(m.tDyn("Cancel"), func() bool { return false }, func() {
					m.cancelRename(account.ID)
				}).Label("Cancel renaming " + account.Name).Disabled(draft.busy)
			} else {
				ui.Text(account.Name).Style(m.uiText(13, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
				m.textButtonDyn(m.tDyn("Rename"), func() bool { return false }, func() {
					m.startRename(account.ID)
				}).Label("Rename " + account.Name)
				m.textButtonDyn(m.tDyn("Sign in"), func() bool { return false }, func() {
					m.signInAccount(account.ID)
				}).Label("Sign in to " + account.Name)
				m.textButtonDyn(m.tDyn("Remove"), func() bool { return false }, func() {
					m.askRemoveAccount(account.ID)
				}).Label("Remove " + account.Name)
				m.textButtonDyn(m.tDyn("Capabilities"), func() bool {
					return m.accountCapabilitiesOpen(account.ID)
				}, func() {
					m.toggleAccountCapabilities(account.ID)
				}).Label("Capabilities of " + account.Name)
			}
		})
		if m.accountCapabilitiesOpen(account.ID) {
			ui.Dynamic(func() { m.accountCapabilitiesView(account.Agent, account.ID, account.Name) })
		}
		if draft := m.accounts.rename[account.ID]; draft != nil && draft.busy {
			ui.Text(m.tDyn("Renaming the account...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
		if draft := m.accounts.rename[account.ID]; draft != nil && draft.err != "" {
			refused := ui.Text(draft.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			m.revealRefusal(draft, refused)
		}
		if draft := m.accounts.signIn[account.ID]; draft != nil && draft.err != "" {
			ui.Text(draft.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
		m.accountRemoveView(account)
	})
}

// accountRemoveView draws the removal the person is deciding for one added
// account: its conversations that still use it, its settings folder, the
// choice to delete that folder, and the confirmation.
func (m *Model) accountRemoveView(account daemonlink.Account) {
	draft := m.accounts.remove[account.ID]
	if draft == nil {
		return
	}
	if draft.err != "" {
		ui.Text(draft.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
	}
	if !draft.checked {
		if draft.busy {
			ui.Text(m.tDyn("Checking the account...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
		return
	}
	ui.Column().Label("Remove the account "+account.Name).Style(
		s.Padding(8, 10), s.Gap(6), s.Radius(cornerControl), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), s.Background(m.tok("bgSurface")),
	).Children(func() {
		ui.Text(func() string { return m.tf("Remove the account %q?", account.Name) }).Style(m.uiText(12, s.FontWeight(s.Semibold)), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
		if len(draft.sessions) == 0 {
			ui.Text(m.tDyn("No conversation uses this account.")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
		} else {
			ui.Text(m.tDyn("Conversations that still use this account:")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			ui.Column().Label("Account sessions list").Style(s.Gap(2)).Children(func() {
				for _, session := range draft.sessions {
					title := strings.TrimSpace(session.Title)
					if title == "" {
						title = m.t("Untitled conversation")
					}
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(title).Style(m.uiText(12, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
						if session.Running {
							ui.Text(m.tDyn("Running")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("signalRed")))
						}
					})
				}
			})
			ui.Text(m.tDyn("A message in one of these conversations is refused once the account is gone: open a new conversation with another account to continue.")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
		if draft.folder != "" {
			ui.Text(func() string { return m.tf("Its settings folder is %s", draft.folder) }).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
		}
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			deletes := func() bool { return draft.deleteFolder }
			asSwitch(m.textButtonDyn(m.tDyn("Delete the folder too"), deletes, func() {
				m.toggleDeleteFolder(account.ID)
			}), deletes).Label("Delete the settings folder of " + account.Name + " too")
			ui.Text(func() string {
				if draft.deleteFolder {
					return m.t("The settings folder is deleted with the account.")
				}
				return m.t("The settings folder stays where it is.")
			}).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButtonDyn(m.tDyn("Remove account"), func() bool { return false }, func() {
				m.confirmRemoveAccount(account.ID)
			}).Label("Confirm removing " + account.Name).Disabled(draft.busy)
			m.textButtonDyn(m.tDyn("Keep it"), func() bool { return false }, func() {
				m.cancelRemoveAccount(account.ID)
			}).Label("Keep " + account.Name).Disabled(draft.busy)
		})
		if draft.busy {
			ui.Text(m.tDyn("Removing the account...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		}
	})
}

// addAccountRow draws the field and button that add an account to one agent.
func (m *Model) addAccountRow(entry daemonlink.AccountAgent) {
	name := entry.DisplayName
	if name == "" {
		name = entry.ID
	}
	draft := m.addDraft(entry.ID)
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.TextInput(draft.name).OnSubmit(func() {
			m.addAccount(entry.ID)
		}).Placeholder(m.tDyn("New account name")).Label("New account name for "+name).Style(s.Grow(1), s.MinWidth(0))
		m.textButtonDyn(m.tDyn("Add"), func() bool { return false }, func() {
			m.addAccount(entry.ID)
		}).Label("Add an account for " + name)
	})
	if draft.err != "" {
		refused := captioned("Add account error", func() {
			ui.Text(draft.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		})
		m.revealRefusal(draft, refused)
	}
}

// ---------------------------------------------------------------------------
// The composer: which account a conversation runs in

// accountPicker shows the account of the conversation on screen, and for a
// new conversation the account it will run in. Only an agent that keeps
// added accounts offers a choice; its default account is what a new
// conversation runs in until the person picks another.
func (m *Model) accountPicker() {
	if m.mode != ModeLive || m.shell.Rail().ActiveProjectID() == "" {
		return
	}
	if session, ok := m.selectedSession(); ok {
		for _, record := range m.Snapshot().Sessions {
			if record.ID != session.ID || record.Agent == "" {
				continue
			}
			label, removed := m.sessionAccount(record)
			// The default sign-in of an agent that has no second account is
			// the only account there is: naming it on every conversation would
			// only add a line that says nothing.
			if label != "" && record.Account == "" && !m.agentKeepsAccounts(record.Agent) {
				label = ""
			}
			switch {
			case removed:
				ui.Text(m.tDyn("Account removed")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("signalRed")))
			case label != "":
				ui.Text(label).Label("Account of this conversation: "+label).Style(m.metaText(), s.SingleLine(true), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
		}
		return
	}
	next := m.nextAgent()
	if next.ID == "" {
		return
	}
	entry, ok := m.accountAgent(next.ID)
	if !ok || !entry.Supported {
		return
	}
	removed := m.chosenAccountRemoved(next.ID)
	if len(entry.Accounts) == 0 && !removed {
		return
	}
	label := m.chosenAccountName(entry)
	if removed {
		label += " (removed)"
	}
	open := m.accounts.pickerOpen
	button := asButton(ui.Row()).Label("Account: "+label).Style(
		s.Height(24), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Gap(4), s.Radius(cornerControl), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		open.Set(!open.Peek())
	})
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		ui.Text(label).Style(m.uiText(12, s.SingleLine(true)), s.TextColor(m.tok("textSecondary")))
		m.iconView("chevron-down", 12, "textMuted")
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label("Accounts").Style(
			s.Width(240), s.Padding(6), s.Gap(0), s.Radius(cornerControl), s.Background(m.tok("bgElevated")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), m.panelShadow(),
		)
		chosen := m.newAccount()
		m.pickerRow(m.t(accountDefaultName(entry)), chosen == "", func() {
			open.Set(false)
			m.chooseAccount(next.ID, "")
			m.composerFocus.Set(true)
		})
		for _, account := range entry.Accounts {
			id := account.ID
			m.pickerRow(account.Name, chosen == id, func() {
				open.Set(false)
				m.chooseAccount(next.ID, id)
				m.composerFocus.Set(true)
			})
		}
	}, ui.Placement{Side: ui.SideTop, Offset: 6})
}

// accountRemovedNoticeView says why a conversation whose account was removed
// can not answer, and what to do about it.
func (m *Model) accountRemovedNoticeView() {
	ui.Text(m.tDyn("The account this conversation runs in was removed, so the agent can no longer answer here. Start a new conversation and pick another account to continue.")).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
	)
}

// nextAccountRemovedNoticeView says why a new conversation can not be sent
// while the account it is set to run in was removed, and what to do about it.
func (m *Model) nextAccountRemovedNoticeView() {
	ui.Text(m.tDyn("Account removed. Pick another account.")).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")),
	)
}
