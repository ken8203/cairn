package machine

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const ghTimeout = 20 * time.Second

const noMergedPR = "no merged PR"

type taskAt struct {
	Root string `json:"root"`
	Task string `json:"task"`
}

type Mail struct {
	Report []byte `json:"report"`
	Record []byte `json:"record"`
}

type presence struct {
	Task  bool   `json:"task"`
	Trail string `json:"trail,omitzero"`
}

// HasTask says whether the machine has a task of that name which clean has not retired,
// and the trail its mailbox's record names, retired or not.
func (m Checked) HasTask(task string) (has bool, trail string, err error) {
	var p presence
	err = m.run(sshTimeout, "has", taskAt{m.Root, task}, &p)
	return p.Task, p.Trail, err
}

func has(t taskAt) (presence, error) {
	box, err := mailboxDir(t.Root, t.Task)
	if err != nil {
		return presence{}, err
	}
	switch _, err := os.Stat(box); {
	case errors.Is(err, fs.ErrNotExist):
		return presence{}, nil
	case err != nil:
		return presence{}, err
	}
	record, err := readRecord(box)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return presence{}, err
	}
	return presence{Task: !retired(box), Trail: record.Trail}, nil
}

type removal struct {
	Did []string `json:"did"`
}

func (m Checked) Collect(task string) (mail Mail, err error) {
	err = m.run(sshTimeout, "collect", taskAt{m.Root, task}, &mail)
	return mail, err
}

// Clean returns a line for each thing it did or found nothing to do about.
func (m Checked) Clean(task string) ([]string, error) {
	var r removal
	err := m.run(gitTimeout, "clean", taskAt{m.Root, task}, &r)
	return r.Did, err
}

func collect(t taskAt) (Mail, error) {
	box, err := mailboxDir(t.Root, t.Task)
	if err != nil {
		return Mail{}, err
	}
	report, err := need(box, ReportFile)
	if err != nil {
		return Mail{}, err
	}
	record, err := need(box, RecordFile)
	return Mail{report, record}, err
}

func need(box, name string) ([]byte, error) {
	data, err := read(box, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no %s in %s", name, box)
	}
	return data, err
}

// read keeps to the folder, whatever a link in it says.
func read(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(name)
}

func clean(t taskAt) (removal, error) {
	box, err := mailboxDir(t.Root, t.Task)
	if err != nil {
		return removal{}, err
	}
	if _, err := os.Stat(box); errors.Is(err, fs.ErrNotExist) {
		return removal{[]string{"no mailbox " + box}}, nil
	}
	var did []string
	record, err := readRecord(box)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		did = append(did, "no "+RecordFile+" in "+box)
	case err != nil:
		return removal{}, err
	}
	if record.Branch == "" {
		did = append(did, "no worktree: the task has no branch")
	} else {
		dropped, err := dropWorktree(record.Clone, t.Task, cleanable(record.Branch))
		if err != nil {
			return removal{}, err
		}
		did = append(did, dropped...)
	}
	if err := retire(box); err != nil {
		return removal{}, err
	}
	return removal{append(did, "kept the mailbox "+box)}, nil
}

func readRecord(box string) (r Record, err error) {
	data, err := read(box, RecordFile)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Join(box, RecordFile), err)
	}
	return r, nil
}

// A worktree's .git is a file.
func mainClone(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && fi.IsDir()
}

// A judgement says why the branch of a worktree about to be removed has to stay, if it
// does. An error leaves the worktree too.
type judgement func(clone string, c checkout, base string) (keep string, err error)

// The branch cleanable may let go is the one git says the worktree has; the recorded one,
// which the worker can write, only has to agree.
func cleanable(recorded string) judgement {
	return func(clone string, c checkout, base string) (string, error) {
		switch {
		case c.branch == "":
			// Removing the worktree would leave its commits to git's gc.
			held, err := Git(clone, "for-each-ref", "--count=1", "--contains", c.head)
			if err == nil && held == "" {
				err = fmt.Errorf("%s is on no branch, with commits no ref has; put them on a branch there, then run clean again", c.path)
			}
			return "", err
		case c.branch != recorded:
			return "the task's record names " + recorded, nil
		case c.head == base:
			return "", nil
		}
		why, err := unmerged(clone, c.branch)
		if err != nil {
			why = err.Error()
		}
		return why, nil
	}
}

func dropWorktree(clone, task string, judge judgement) (did []string, err error) {
	if clone, err = expand(clone); err != nil {
		return nil, err
	}
	if !mainClone(clone) {
		return []string{"no worktree: no main clone at " + clone}, nil
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(clone))
	if err != nil {
		return nil, err
	}
	// git lists a worktree by its real path.
	at := Worktree(filepath.Join(parent, filepath.Base(clone)), task)
	all, err := checkouts(clone)
	if err != nil {
		return nil, err
	}
	ref := baseRef(task)
	// Empty without the ref.
	base, _ := Git(clone, "rev-parse", "-q", "--verify", ref)
	if i := slices.IndexFunc(all, func(c checkout) bool { return c.path == at }); i < 0 {
		did = append(did, "no worktree "+at)
	} else {
		keep, err := judge(clone, all[i], base)
		if err != nil {
			return nil, err
		}
		// git's own check for untracked files obeys the user's config, which can hide them.
		if _, err := Git(clone, "-c", "status.showUntrackedFiles=normal", "worktree", "remove", at); err != nil {
			return nil, err
		}
		did = append(did, "removed the worktree "+at)
		switch branch := all[i].branch; {
		case branch == "":
			did = append(did, "no branch: the worktree was on none")
		case keep != "":
			did = append(did, "kept the branch "+branch+": "+keep)
		default:
			if _, err := Git(clone, "branch", "-q", "-D", branch); err != nil {
				return nil, err
			}
			did = append(did, "deleted the branch "+branch)
		}
	}
	if base == "" {
		return append(did, "no "+ref), nil
	}
	if _, err := Git(clone, "update-ref", "-d", ref); err != nil {
		return nil, err
	}
	return append(did, "removed "+ref), nil
}

type checkout struct {
	// branch is empty when HEAD is on none.
	path, head, branch string
	locked             bool
}

func checkouts(clone string) ([]checkout, error) {
	list, err := Git(clone, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var all []checkout
	for entry := range strings.SplitSeq(list, "\n\n") {
		var c checkout
		for line := range strings.SplitSeq(entry, "\n") {
			switch key, value, _ := strings.Cut(line, " "); key {
			case "worktree":
				c.path = value
			case "HEAD":
				c.head = value
			case "branch":
				c.branch = strings.TrimPrefix(value, "refs/heads/")
			case "locked":
				c.locked = true
			}
		}
		all = append(all, c)
	}
	return all, nil
}

// unmerged says why a branch has to stay, or nothing once GitHub has its work: a PR from
// the clone's own repo, not from a fork's branch of the same name, is merged, nothing was
// committed since, and the tip was pushed. A squash merge leaves no ancestry to ask git
// about, and a rewritten PR's head is not the branch's.
func unmerged(clone, branch string) (why string, err error) {
	log, err := Git(clone, "log", "-1", "--format=%H %ct", "refs/heads/"+branch, "--")
	if err != nil {
		return "", err
	}
	tip, seconds, _ := strings.Cut(log, " ")
	committed, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil {
		return "", err
	}
	var prs []struct {
		MergedAt time.Time `json:"mergedAt"`
		Fork     bool      `json:"isCrossRepository"`
		Head     string    `json:"headRefOid"`
	}
	if err := gh(clone, &prs, "pr", "list", "--head", branch, "--state", "merged", "--json", "mergedAt,isCrossRepository,headRefOid"); err != nil {
		return "", err
	}
	var merged time.Time
	var isHead bool
	for _, pr := range prs {
		if pr.Fork {
			continue
		}
		isHead = isHead || pr.Head == tip
		if pr.MergedAt.After(merged) {
			merged = pr.MergedAt
		}
	}
	if merged.IsZero() {
		return noMergedPR, nil
	}
	return beyondPR(clone, branchTip{branch, tip, time.Unix(committed, 0)}, "merged", merged, isHead)
}

type branchTip struct {
	name, tip string
	committed time.Time
}

// beyondPR says what a branch has that its finished PR may not, or nothing.
func beyondPR(clone string, b branchTip, how string, ended time.Time, isHead bool) (why string, err error) {
	switch {
	case b.committed.After(ended):
		return "committed to since its PR " + how, nil
	case isHead:
		return "", nil
	}
	pushed, err := Git(clone, "for-each-ref", "--count=1", "--contains", b.tip, "refs/remotes")
	if err == nil && pushed == "" {
		why = "it has commits that were never pushed"
	}
	return why, err
}

func gh(dir string, out any, args ...string) error {
	b, err := output(ghTimeout, dir, nil, "gh", args...)
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		return fmt.Errorf("gh %s %s: %w", args[0], args[1], err)
	}
	return nil
}
