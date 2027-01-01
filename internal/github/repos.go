package github

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AccountRepo is one of the account's, as the app page lists it.
type AccountRepo struct {
	// Name is owner/name.
	Name     string    `json:"name"`
	About    string    `json:"about,omitempty"`
	Private  bool      `json:"private"`
	PushedAt time.Time `json:"pushedAt"`
}

// repoLimit is how many of them are listed. The page also takes a name that
// is not among them.
const repoLimit = 300

// Repos lists the account's own repos, the one pushed to last first. Those
// of an organisation are not among them: gh lists one owner's at a time.
func (c Client) Repos(ctx context.Context) ([]AccountRepo, error) {
	res, err := c.runner().Run(ctx, Command{Args: []string{"repo", "list", "--no-archived",
		"--limit", strconv.Itoa(repoLimit), "--json", "nameWithOwner,description,isPrivate,pushedAt"}})
	switch {
	case err != nil:
		return nil, err
	case res.ExitCode == 0:
	case res.ExitCode == 4, strings.Contains(res.Stderr, "HTTP 401"):
		return nil, ErrNotSignedIn
	case offline(res.Stderr):
		return nil, ErrOffline
	default:
		return nil, errors.New(firstLine(res.Stderr, res.Stdout))
	}
	var list []struct {
		NameWithOwner, Description string
		IsPrivate                  bool
		PushedAt                   time.Time // null for one nothing was pushed to
	}
	if err := json.Unmarshal([]byte(res.Stdout), &list); err != nil {
		return nil, err
	}
	repos := make([]AccountRepo, 0, len(list))
	for _, r := range list {
		repos = append(repos, AccountRepo{r.NameWithOwner, r.Description, r.IsPrivate, r.PushedAt})
	}
	return repos, nil
}

var (
	repoLink = regexp.MustCompile(`^(?:(?:https?://)?(?:www\.)?github\.com/|(?:ssh://)?git@github\.com[:/])`)
	repoName = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)/([A-Za-z0-9._-]+)$`)
)

// ParseRepo is the owner/name that a person means: written so, or as a link
// to anything in the repo. ok is false for what is no repo on GitHub.
func ParseRepo(said string) (name string, ok bool) {
	said = strings.TrimSpace(said)
	if link := repoLink.FindString(said); link != "" {
		said, _, _ = strings.Cut(said[len(link):], "?")
		said, _, _ = strings.Cut(said, "#")
		if parts := strings.Split(said, "/"); len(parts) > 2 {
			said = parts[0] + "/" + parts[1]
		}
	}
	m := repoName.FindStringSubmatch(said)
	if m == nil {
		return "", false
	}
	repo := strings.TrimSuffix(m[2], ".git")
	return m[1] + "/" + repo, repo != "" && repo != "." && repo != ".."
}

// CloneURL is where the repo owner/name is cloned from.
func CloneURL(name string) string { return "https://" + Host + "/" + name + ".git" }

// CredentialConfig are the git settings that have a clone ask gh, the
// program at path, who it is to GitHub, as `gh auth setup-git` has every
// repo do. git keeps the question in the clone, and no answer.
func CredentialConfig(path string) []string {
	key := "credential.https://" + Host + ".helper="
	// The blank one drops the helpers of the person's own settings, which
	// would be asked first.
	return []string{key, key + "!'" + strings.ReplaceAll(path, "'", `'\''`) + "' auth git-credential"}
}
