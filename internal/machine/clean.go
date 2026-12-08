package machine

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const ghTimeout = 20 * time.Second

type taskAt struct {
	Root string `json:"root"`
	Task string `json:"task"`
}

type Mail struct {
	Report []byte `json:"report"`
	Record []byte `json:"record"`
}

type presence struct {
	Task bool `json:"task"`
}

// HasTask says whether the machine has a task of that name which clean has not retired.
func (m Checked) HasTask(task string) (bool, error) {
	var p presence
	err := m.run(sshTimeout, "has", taskAt{m.Root, task}, &p)
	return p.Task, err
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
	return presence{!retired(box)}, nil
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
	var record Record
	switch data, err := read(box, RecordFile); {
	case errors.Is(err, fs.ErrNotExist):
		did = append(did, "no "+RecordFile+" in "+box)
	case err != nil:
		return removal{}, err
	default:
		if err := json.Unmarshal(data, &record); err != nil {
			return removal{}, fmt.Errorf("%s: %w", filepath.Join(box, RecordFile), err)
		}
	}
	if record.Branch == "" {
		did = append(did, "no worktree: the task has no branch")
	} else {
		dropped, err := dropWorktree(record.Clone, t.Task, record.Branch)
		if err != nil {
			return removal{}, err
		}
		did = append(did, dropped...)
	}
	if err := write(box, File{Name: cleanedFile, Mode: 0o644}); err != nil {
		return removal{}, err
	}
	return removal{append(did, "kept the mailbox "+box)}, nil
}

// The branch dropWorktree may delete is the one git says the worktree has; the recorded
// one, which the worker can write, only has to agree.
func dropWorktree(clone, task, recorded string) (did []string, err error) {
	if clone, err = expand(clone); err != nil {
		return nil, err
	}
	if fi, err := os.Stat(filepath.Join(clone, ".git")); err != nil || !fi.IsDir() {
		return []string{"no worktree: no main clone at " + clone}, nil
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(clone))
	if err != nil {
		return nil, err
	}
	// git lists a worktree by its real path.
	at := Worktree(filepath.Join(parent, filepath.Base(clone)), task)
	head, branch, found, err := worktree(clone, at)
	if err != nil {
		return nil, err
	}
	ref := baseRef(task)
	// Empty without the ref.
	base, _ := Git(clone, "rev-parse", "-q", "--verify", ref)
	if !found {
		did = append(did, "no worktree "+at)
	} else {
		var keep string
		switch {
		case branch == "":
			// Removing the worktree would leave its commits to git's gc.
			held, err := Git(clone, "for-each-ref", "--count=1", "--contains", head)
			if err != nil {
				return nil, err
			}
			if held == "" {
				return nil, fmt.Errorf("%s is on no branch, with commits no ref has; put them on a branch there, then run clean again", at)
			}
		case branch != recorded:
			keep = "the task's record names " + recorded
		case head == base:
		default:
			keep = unmerged(clone, branch)
		}
		// git's own check for untracked files obeys the user's config, which can hide them.
		if _, err := Git(clone, "-c", "status.showUntrackedFiles=normal", "worktree", "remove", at); err != nil {
			return nil, err
		}
		did = append(did, "removed the worktree "+at)
		switch {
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

// worktree reads the clone's worktree at a path. branch is empty when its HEAD is on none.
func worktree(clone, at string) (head, branch string, found bool, err error) {
	list, err := Git(clone, "worktree", "list", "--porcelain")
	if err != nil {
		return "", "", false, err
	}
	for entry := range strings.SplitSeq(list, "\n\n") {
		lines := strings.Split(entry, "\n")
		if lines[0] != "worktree "+at {
			continue
		}
		for _, line := range lines[1:] {
			if h, ok := strings.CutPrefix(line, "HEAD "); ok {
				head = h
			}
			if b, ok := strings.CutPrefix(line, "branch refs/heads/"); ok {
				branch = b
			}
		}
		return head, branch, true, nil
	}
	return "", "", false, nil
}

// unmerged says why a branch has to stay, or nothing once GitHub has its work: a PR from
// the clone's own repo, not from a fork's branch of the same name, is merged, nothing was
// committed since, and the tip was pushed. A squash merge leaves no ancestry to ask git
// about, and a rewritten PR's head is not the branch's.
func unmerged(clone, branch string) string {
	log, err := Git(clone, "log", "-1", "--format=%H %ct", "refs/heads/"+branch, "--")
	if err != nil {
		return err.Error()
	}
	tip, seconds, _ := strings.Cut(log, " ")
	committed, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil {
		return err.Error()
	}
	var prs []struct {
		MergedAt time.Time `json:"mergedAt"`
		Fork     bool      `json:"isCrossRepository"`
		Head     string    `json:"headRefOid"`
	}
	if err := gh(clone, &prs, "pr", "list", "--head", branch, "--state", "merged", "--json", "mergedAt,isCrossRepository,headRefOid"); err != nil {
		return err.Error()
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
	switch {
	case merged.IsZero():
		return "no merged PR"
	case time.Unix(committed, 0).After(merged):
		return "committed to since its PR merged"
	case isHead:
		return ""
	}
	pushed, err := Git(clone, "for-each-ref", "--count=1", "--contains", tip, "refs/remotes")
	if err != nil {
		return err.Error()
	}
	if pushed == "" {
		return "it has commits that were never pushed"
	}
	return ""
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
