package gh

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Commit is one commit on main, reduced to what the System page shows.
type Commit struct {
	SHA     string
	Short   string // first 7 characters of SHA
	Subject string // first line of the message
	Date    time.Time
	URL     string
}

// RecentCommits lists the newest n commits on main that touched path (a
// directory such as "admin-app/" or a single file).
func (c *Client) RecentCommits(ctx context.Context, path string, n int) ([]Commit, error) {
	q := url.Values{}
	q.Set("sha", "main")
	q.Set("path", path)
	q.Set("per_page", strconv.Itoa(n))
	var raw []struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
		Commit  struct {
			Message   string `json:"message"`
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := c.do(ctx, http.MethodGet, c.repoPath("/commits?"+q.Encode()), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Commit, 0, len(raw))
	for _, r := range raw {
		short := r.SHA
		if len(short) > 7 {
			short = short[:7]
		}
		subject, _, _ := strings.Cut(r.Commit.Message, "\n")
		out = append(out, Commit{
			SHA: r.SHA, Short: short, Subject: strings.TrimSpace(subject),
			Date: r.Commit.Committer.Date, URL: r.HTMLURL,
		})
	}
	return out, nil
}

// Touches reports whether anything changed between base and head under one of
// the prefixes (a directory such as "admin-app/" or an exact file path).
//
// It answers yes or no only. GitHub's compare lists `files` for the whole
// range and its commits[] carry no file list, so which commit touched what
// cannot be recovered from this call.
// GitHub's compare API lists at most 300 files, so a live build very far
// behind main could read as up to date; accepted as a known limit for this repo.
func (c *Client) Touches(ctx context.Context, base, head string, prefixes []string) (bool, error) {
	var cmp struct {
		Files []struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if err := c.do(ctx, http.MethodGet, c.repoPath("/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head)), nil, &cmp); err != nil {
		return false, err
	}
	for _, f := range cmp.Files {
		for _, p := range prefixes {
			if strings.HasPrefix(f.Filename, p) {
				return true, nil
			}
		}
	}
	return false, nil
}
