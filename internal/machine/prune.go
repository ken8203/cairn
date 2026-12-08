package machine

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	reportAge  = 24 * time.Hour
	mailboxAge = 14 * 24 * time.Hour
	refAge     = time.Hour
	// pruneTime leaves an answer time to get back before the coordinator stops waiting.
	pruneTime   = gitTimeout - time.Minute
	branchBatch = 50
	outOfTime   = "ran out of time; run `cairn prune` again"
)

var errChanged = errors.New("changed since the scan")

type Kind string

const (
	WorktreeItem Kind = "worktree"
	WorkerItem   Kind = "worker"
	MailboxItem  Kind = "mailbox"
	BranchItem   Kind = "branch"
	RefItem      Kind = "ref"
	RepoItem     Kind = "repo"
	MachineItem  Kind = "machine"
)

type Verdict string

const (
	Prune Verdict = "prune"
	Keep  Verdict = "keep"
	Skip  Verdict = "skip"
)

// Item is one thing `cairn prune` can act on. Repo is a main clone's folder under the
// root, and Name the task, mailbox folder or branch.
type Item struct {
	Kind Kind   `json:"kind"`
	Repo string `json:"repo,omitempty"`
	Name string `json:"name,omitempty"`
}

func (i Item) String() string {
	switch i.Kind {
	case WorktreeItem:
		return Worktree(i.Repo, i.Name)
	case BranchItem:
		return i.Repo + ":" + i.Name
	case RefItem:
		return i.Repo + ":" + baseRef(i.Name)
	case MachineItem:
		return "-"
	}
	return i.Name
}

type Finding struct {
	Item
	Verdict Verdict `json:"verdict"`
	Reason  string  `json:"reason"`
	// EndSessions says the worker sessions labelled Name go with the pruned item.
	EndSessions bool `json:"end_sessions,omitzero"`
}

// Session is the Rex sessions of one label taken together. Only one with a Worker window
// is ever ended.
type Session struct {
	State  string `json:"state"`
	Worker bool   `json:"worker,omitzero"`
}

// Sweep asks a machine what coordinators left on it. Sessions is of every session of its
// Rex server, by label.
type Sweep struct {
	Root     string             `json:"root"`
	Sessions map[string]Session `json:"sessions"`
	// Only are the items to remove, as a scan named them.
	Only []Item `json:"only,omitempty"`
}

func (m Checked) Scan(sessions map[string]Session) (found []Finding, err error) {
	err = m.run(gitTimeout, "scan", Sweep{Root: m.Root, Sessions: sessions}, &found)
	return found, err
}

// Prune removes those of the items that a scan made now would still say to.
func (m Checked) Prune(sessions map[string]Session, items []Item) (found []Finding, err error) {
	err = m.run(gitTimeout, "prune", Sweep{m.Root, sessions, items}, &found)
	return found, err
}

func scan(in Sweep) ([]Finding, error) { return sweep(in, false, time.Now().Add(pruneTime)) }

func prune(in Sweep) ([]Finding, error) { return sweep(in, true, time.Now().Add(pruneTime)) }

type repo struct {
	name, dir string
	// checkouts is empty when git can't read the clone.
	checkouts []checkout
}

type mailbox struct {
	dir, task string
	record    Record
	recordErr error
	retired   bool
}

type sweeper struct {
	root     string
	sessions map[string]Session
	repos    []repo
	boxes    map[string]mailbox
	apply    bool
	only     []Item
	deadline time.Time
	found    []Finding
}

func sweep(in Sweep, apply bool, deadline time.Time) ([]Finding, error) {
	root, err := expand(in.Root)
	if err != nil {
		return nil, err
	}
	s := &sweeper{sessions: in.Sessions, apply: apply, only: in.Only, deadline: deadline, boxes: map[string]mailbox{}}
	// git lists a worktree by its real path.
	switch s.root, err = filepath.EvalSymlinks(root); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := errors.Join(s.readRepos(), s.readMailboxes()); err != nil {
			return nil, err
		}
		s.worktrees()
		s.workers()
		s.mailboxes()
		s.branches()
		s.refs()
	}
	for _, item := range s.only {
		if !slices.ContainsFunc(s.found, func(f Finding) bool { return f.Item == item }) {
			s.found = append(s.found, Finding{Item: item, Verdict: Skip, Reason: errChanged.Error()})
		}
	}
	return s.found, nil
}

func (s *sweeper) wanted(item Item) bool { return !s.apply || slices.Contains(s.only, item) }

func (s *sweeper) late() bool { return time.Now().After(s.deadline) }

func (s *sweeper) add(f Finding, remove func() error) {
	if s.apply && f.Verdict == Prune {
		if s.late() {
			f.Verdict, f.Reason = Skip, outOfTime
		} else if err := remove(); err != nil {
			f.Verdict, f.Reason = Skip, err.Error()
		}
	}
	s.found = append(s.found, f)
}

func (s *sweeper) broken(repo string, err error) {
	s.found = append(s.found, Finding{Item: Item{Kind: RepoItem, Name: repo}, Verdict: Skip, Reason: err.Error()})
}

func (s *sweeper) readRepos() error {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, e := range entries {
		dir := filepath.Join(s.root, e.Name())
		if !mainClone(dir) {
			continue
		}
		real, err := filepath.EvalSymlinks(dir)
		// A link to a clone beside it is not the name that clone's worktrees take.
		if err != nil || seen[real] || real != dir && filepath.Dir(real) == s.root {
			continue
		}
		seen[real] = true
		all, err := checkouts(dir)
		if err != nil {
			s.broken(e.Name(), err)
		}
		s.repos = append(s.repos, repo{e.Name(), dir, all})
	}
	return nil
}

// readMailboxes takes only the folders cairn made: named for a task, or moved aside from
// one, and holding a record.
func (s *sweeper) readMailboxes() error {
	dir := filepath.Join(s.root, mailboxes)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		task, stamp, moved := strings.Cut(e.Name(), ".")
		if _, err := time.Parse(archiveStamp, stamp); !e.IsDir() || CheckTask(task) != nil || moved && err != nil {
			continue
		}
		box := mailbox{dir: filepath.Join(dir, e.Name()), task: task}
		box.record, box.recordErr = readRecord(box.dir)
		if errors.Is(box.recordErr, fs.ErrNotExist) {
			continue
		}
		box.retired = retired(box.dir)
		s.boxes[e.Name()] = box
	}
	return nil
}

func (s *sweeper) hasWorktree(task string, r Record) bool {
	var clones []string
	for _, repo := range s.repos {
		clones = append(clones, repo.dir)
	}
	if named, err := expand(r.Clone); err == nil {
		clones = append(clones, named)
	}
	return slices.ContainsFunc(clones, func(clone string) bool {
		_, err := os.Lstat(Worktree(clone, task))
		return err == nil
	})
}

func Busy(state string) bool { return state == "working" || state == "blocked" || state == "unknown" }

func (s *sweeper) worktrees() {
	for _, r := range s.repos {
		for _, c := range r.checkouts {
			task, ok := strings.CutPrefix(filepath.Base(c.path), r.name+".")
			item := Item{WorktreeItem, r.name, task}
			if !ok || filepath.Dir(c.path) != s.root || CheckTask(task) != nil || !s.wanted(item) {
				continue
			}
			verdict, reason := s.judgeWorktree(r, c, task)
			box, mine := s.boxes[task]
			// Another repo's worktree of this name is no part of the task.
			own := mine && !box.retired && sameDir(box.record.Clone, r.dir)
			s.add(Finding{item, verdict, reason, own && s.sessions[task].Worker}, func() error {
				if _, err := dropWorktree(r.dir, task, unmoved(c)); err != nil || !own {
					return err
				}
				return retire(box.dir)
			})
		}
	}
}

func sameDir(recorded, dir string) bool {
	named, err := expand(recorded)
	if err != nil {
		return false
	}
	a, errA := os.Stat(named)
	b, errB := os.Stat(dir)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func unmoved(judged checkout) judgement {
	return func(_ string, now checkout, _ string) (string, error) {
		if now.head != judged.head || now.branch != judged.branch {
			return "", errChanged
		}
		return "", nil
	}
}

func hasOpenPR(clone, branch string) (bool, error) {
	var prs []branchPR
	err := gh(clone, &prs, "pr", "list", "--head", branch, "--state", "open", "--json", "isCrossRepository")
	return slices.ContainsFunc(prs, ownPR), err
}

func (s *sweeper) judgeWorktree(r repo, c checkout, task string) (Verdict, string) {
	if c.branch == "" {
		return Keep, "on no branch"
	}
	if slices.Contains(defaultBranches(r.dir), c.branch) {
		return Keep, "on the default branch"
	}
	// A new task's branch can have the name of a PR merged before it.
	if base, err := Git(r.dir, "rev-parse", "-q", "--verify", baseRef(task)); err == nil && base == c.head {
		return Keep, "nothing committed on " + c.branch
	}
	if s.late() {
		return Skip, outOfTime
	}
	why, err := unmerged(r.dir, c.branch)
	switch {
	case err != nil:
		return Skip, err.Error()
	case why == noMergedPR:
		return Keep, why
	case why != "":
		return Skip, why
	}
	switch open, err := hasOpenPR(r.dir, c.branch); {
	case err != nil:
		return Skip, err.Error()
	case open:
		return Keep, "it has an open PR"
	}
	// The branch comes from git; the record, which the worker can write, only has to agree.
	if box, ok := s.boxes[task]; ok && box.recordErr != nil {
		return Skip, box.recordErr.Error()
	} else if ok && box.record.Branch != c.branch {
		return Skip, "the task's record names " + cmp.Or(box.record.Branch, "no branch")
	}
	if c.locked {
		return Skip, "the worktree is locked"
	}
	// One deleted by hand has nothing left to lose.
	if _, err := os.Stat(c.path); !errors.Is(err, fs.ErrNotExist) {
		// The user's git config can hide untracked files, which removing would delete.
		changes, err := Git(c.path, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
		if err != nil {
			return Skip, err.Error()
		}
		if changes != "" {
			return Skip, "uncommitted changes"
		}
	}
	if state := s.sessions[task].State; Busy(state) {
		return Skip, "its worker is " + state
	}
	return Prune, "its PR is merged"
}

func (s *sweeper) workers() {
	for _, task := range slices.Sorted(maps.Keys(s.sessions)) {
		box, ok := s.boxes[task]
		item := Item{Kind: WorkerItem, Name: task}
		if !ok || !s.sessions[task].Worker || CheckTask(task) != nil || s.hasWorktree(task, box.record) || !s.wanted(item) {
			continue
		}
		verdict, reason := s.judgeWorker(box)
		// Ending the session is the coordinator's part.
		s.add(Finding{item, verdict, reason, true}, func() error { return retire(box.dir) })
	}
}

func (s *sweeper) judgeWorker(box mailbox) (Verdict, string) {
	state := s.sessions[box.task].State
	// Its session can outlive the cleaning, as when ending it failed.
	if box.retired {
		if Busy(state) {
			return Skip, "its worker is " + state
		}
		return Prune, "its task is already cleaned"
	}
	if box.recordErr != nil {
		return Skip, box.recordErr.Error()
	}
	report, err := os.Lstat(filepath.Join(box.dir, ReportFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Keep, "no report"
	}
	if err != nil {
		return Skip, err.Error()
	}
	// A followup adds its review before the worker rewrites the report.
	changed, err := changedAfter(box.dir, time.Now().Add(-reportAge))
	switch {
	case err != nil:
		return Skip, err.Error()
	case time.Since(report.ModTime()) < reportAge:
		return Keep, "its report is less than a day old"
	case changed:
		return Keep, "its mailbox changed less than a day ago"
	case Busy(state):
		return Skip, "its worker is " + state
	}
	return Prune, "it reported over a day ago"
}

func (s *sweeper) mailboxes() {
	old := time.Now().Add(-mailboxAge)
	for _, name := range slices.Sorted(maps.Keys(s.boxes)) {
		box := s.boxes[name]
		item := Item{Kind: MailboxItem, Name: name}
		if _, live := s.sessions[box.task]; live || s.hasWorktree(box.task, box.record) || !s.wanted(item) {
			continue
		}
		changed, err := changedAfter(box.dir, old)
		if err == nil && changed {
			continue
		}
		// An unreadable record may name a worktree elsewhere.
		if err = cmp.Or(err, box.recordErr); err != nil {
			s.add(Finding{Item: item, Verdict: Skip, Reason: err.Error()}, nil)
			continue
		}
		s.add(Finding{Item: item, Verdict: Prune, Reason: "unchanged for 14 days"}, func() error {
			return os.RemoveAll(box.dir)
		})
	}
}

func changedAfter(dir string, t time.Time) (changed bool, err error) {
	err = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil && info.ModTime().After(t) {
			changed, err = true, fs.SkipAll
		}
		return err
	})
	return changed, err
}

type branchPR struct {
	State    string    `json:"state"`
	ClosedAt time.Time `json:"closedAt"`
	Head     string    `json:"headRefOid"`
	Fork     bool      `json:"isCrossRepository"`
}

func ownPR(pr branchPR) bool { return !pr.Fork }

func (s *sweeper) branches() {
	for _, r := range s.repos {
		if len(r.checkouts) == 0 {
			continue
		}
		if _, err := Git(r.dir, "remote", "get-url", "origin"); err != nil {
			continue
		}
		loose, err := s.looseBranches(r)
		if err != nil {
			s.broken(r.name, err)
			continue
		}
		for batch := range slices.Chunk(loose, branchBatch) {
			var prs []*branchPR
			var err error
			if s.late() {
				err = errors.New(outOfTime)
			} else {
				prs, err = endedPRs(r.dir, batch)
			}
			for i, b := range batch {
				item := Item{BranchItem, r.name, b.name}
				if err != nil {
					s.add(Finding{Item: item, Verdict: Skip, Reason: err.Error()}, nil)
					continue
				}
				if prs[i] == nil {
					continue
				}
				verdict, reason := judgeBranch(r.dir, b, *prs[i])
				s.add(Finding{Item: item, Verdict: verdict, Reason: reason}, func() error {
					tip, err := Git(r.dir, "rev-parse", "-q", "--verify", "refs/heads/"+b.name)
					if err != nil || tip != b.tip {
						return cmp.Or(err, errChanged)
					}
					_, err = Git(r.dir, "branch", "-q", "-D", "--", b.name)
					return err
				})
			}
		}
	}
}

func defaultBranches(clone string) []string {
	if head, err := Git(clone, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return []string{strings.TrimPrefix(head, "origin/")}
	}
	return []string{"main", "master"}
}

func (s *sweeper) looseBranches(r repo) ([]branchTip, error) {
	held := defaultBranches(r.dir)
	for _, c := range r.checkouts {
		held = append(held, c.branch)
	}
	out, err := Git(r.dir, "for-each-ref", "--format=%(refname:lstrip=2) %(objectname) %(committerdate:unix)", "refs/heads")
	if err != nil {
		return nil, err
	}
	var loose []branchTip
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) != 3 || slices.Contains(held, f[0]) || !s.wanted(Item{BranchItem, r.name, f[0]}) {
			continue
		}
		seconds, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return nil, err
		}
		loose = append(loose, branchTip{f[0], f[1], time.Unix(seconds, 0)})
	}
	return loose, nil
}

// endedPRs is, for each branch, the newest PR from the repo's own branch of that name,
// or nil if there is none or any of them is open. Names go as GraphQL variables, so none
// is read as part of the query.
func endedPRs(dir string, branches []branchTip) ([]*branchPR, error) {
	var vars, fields strings.Builder
	args := []string{"api", "graphql", "-F", "owner={owner}", "-F", "repo={repo}"}
	for i, b := range branches {
		fmt.Fprintf(&vars, ", $h%d: String!", i)
		fmt.Fprintf(&fields, " h%d: pullRequests(headRefName: $h%[1]d, first: 10, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { state closedAt headRefOid isCrossRepository } }", i)
		// Asked apart, as an open one can be older than the newest ten.
		fmt.Fprintf(&fields, " o%d: pullRequests(headRefName: $h%[1]d, states: [OPEN], first: 100) { nodes { isCrossRepository } }", i)
		args = append(args, "-f", fmt.Sprintf("h%d=%s", i, b.name))
	}
	query := "query($owner: String!, $repo: String!" + vars.String() + ") { repository(owner: $owner, name: $repo) {" + fields.String() + " } }"
	var out struct {
		Data struct {
			Repository map[string]struct {
				Nodes []branchPR `json:"nodes"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := gh(dir, &out, append(args, "-f", "query="+query)...); err != nil {
		return nil, err
	}
	prs := make([]*branchPR, len(branches))
	for i := range branches {
		newest, ok := out.Data.Repository["h"+strconv.Itoa(i)]
		open, answered := out.Data.Repository["o"+strconv.Itoa(i)]
		if !ok || !answered {
			return nil, errors.New("gh api graphql: an answer is missing")
		}
		if slices.ContainsFunc(open.Nodes, ownPR) {
			continue
		}
		if j := slices.IndexFunc(newest.Nodes, ownPR); j >= 0 {
			prs[i] = &newest.Nodes[j]
		}
	}
	return prs, nil
}

func judgeBranch(dir string, b branchTip, pr branchPR) (Verdict, string) {
	how := strings.ToLower(pr.State)
	why, err := beyondPR(dir, b, how, pr.ClosedAt, b.tip == pr.Head)
	switch {
	case err != nil:
		return Skip, err.Error()
	case why != "":
		return Skip, why
	}
	return Prune, "its PR is " + how
}

func (s *sweeper) refs() {
	for _, r := range s.repos {
		if len(r.checkouts) == 0 {
			continue
		}
		out, err := Git(r.dir, "for-each-ref", "--format=%(refname:lstrip=2)", "refs/delegate")
		if err != nil {
			s.broken(r.name, err)
			continue
		}
		for task := range strings.FieldsSeq(out) {
			item := Item{RefItem, r.name, task}
			if CheckTask(task) != nil || s.hasWorktree(task, Record{}) || !s.wanted(item) {
				continue
			}
			if _, err := os.Lstat(filepath.Join(s.root, mailboxes, task)); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
			// A start sets the base before it makes the mailbox, and git writes a new ref
			// as a file.
			if fi, err := os.Stat(filepath.Join(r.dir, ".git", baseRef(task))); err == nil && time.Since(fi.ModTime()) < refAge {
				continue
			}
			s.add(Finding{Item: item, Verdict: Prune, Reason: "no worktree and no mailbox"}, func() error {
				_, err := Git(r.dir, "update-ref", "-d", baseRef(task))
				return err
			})
		}
	}
}
