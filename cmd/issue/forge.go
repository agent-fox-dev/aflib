package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/agent-fox-dev/aflib/envelope"
	"github.com/agent-fox-dev/aflib/issuex"
)

// connect resolves the repository the call works on and builds the client
// for its forge from the environment's configuration. A target that names no
// repository takes the origin remote's of --dir. --forge decides the adapter
// only where the environment cannot: for a repository with no host; with a
// host it must agree with the host's forge. A host the environment cannot
// tell stays an error, since a token must not be sent to a host it was not
// configured for.
func (c *call) connect(t target) *envelope.ErrorInfo {
	dir, err := filepath.Abs(c.opts.dir)
	if err != nil {
		return usageInfo(fmt.Errorf("resolving --dir %q: %w", c.opts.dir, err), nil)
	}
	if info, serr := os.Stat(dir); serr != nil || !info.IsDir() {
		return usageInfo(fmt.Errorf("--dir %s is not a directory", dir), &envelope.FixHint{Flag: "--dir"})
	}
	env := issuex.ReadEnv()
	repo := t.repo
	if !repo.Valid() {
		r, ok := env.DetectRepo(dir)
		if !ok {
			return usageInfo(fmt.Errorf("no repository: the input names none, and %s has no origin remote on a forge "+
				"this command can tell (a self-hosted one is named with GITHUB_API_URL or GITLAB_API_URL); "+
				"give owner/repo or a URL", dir), &envelope.FixHint{Flag: "--dir"})
		}
		repo = r
	}
	c.repo = repo

	forge := issuex.ForgeType(c.opts.forge)
	req := issuex.EnvRequest{Repo: repo, Forge: forge, Dir: dir, UserAgent: tool + "/" + version}
	cfg, err := env.Config(req)
	if err != nil && forge != "" && repo.Host != "" {
		// The host's own forge, to name it in the refusal of --forge.
		req.Forge = ""
		if host, herr := env.Config(req); herr == nil && host.Forge != forge {
			return usageInfo(fmt.Errorf("--forge %s, but %s is on %s", forge, repo.Host, host.Forge),
				&envelope.FixHint{Flag: "--forge", Valid: []string{string(host.Forge)}})
		}
	}
	if err == nil {
		c.client, err = issuex.New(cfg)
	}
	if err != nil {
		return c.classify("forge", fmt.Sprintf("choosing the forge of %s", repo), err)
	}
	c.forge = cfg.Forge
	return nil
}

// tokenEnv names the variables a forge's token is read from.
func tokenEnv(forge issuex.ForgeType) []string {
	switch forge {
	case issuex.ForgeTypeGitHub:
		return []string{"GITHUB_TOKEN", "GH_TOKEN"}
	case issuex.ForgeTypeGitLab:
		return []string{"GITLAB_TOKEN"}
	}
	return []string{"GITHUB_TOKEN", "GH_TOKEN", "GITLAB_TOKEN"}
}

// classify turns an error of issuex into the envelope's error: the stage the
// call was at, a category that says whether running it again could help, and
// a fix hint where one is mechanical. what says what the call was doing.
// A failed request is an *issuex.Error, and its kind and status decide; the
// end of --timeout is the context's error, never an *issuex.Error.
func (c *call) classify(stage, what string, err error) *envelope.ErrorInfo {
	info := (&envelope.ErrorInfo{Stage: stage, Message: what + ": " + err.Error()}).WithCause(err)
	var fe *issuex.Error
	switch {
	case errors.As(err, &fe):
		c.classifyFailedRequest(info, fe, err)
	case errors.Is(err, context.DeadlineExceeded):
		info.Category = envelope.CategoryAborted
		info.Message = fmt.Sprintf("%s: the call did not finish within --timeout %s", what, c.opts.timeout)
		info.FixHint = &envelope.FixHint{Flag: "--timeout"}
	case errors.Is(err, context.Canceled):
		info.Category = envelope.CategoryAborted
	case errors.Is(err, issuex.ErrNoToken):
		info.Category = envelope.CategoryAuth
		info.Message = fmt.Sprintf("%s: no token for %s; set %s", what, forgeName(c.forge), orList(tokenEnv(c.forge)))
		info.FixHint = &envelope.FixHint{Env: tokenEnv(c.forge)}
	case errors.Is(err, issuex.ErrAmbiguousForge), errors.Is(err, issuex.ErrUnsupportedForge):
		info.Category = envelope.CategoryInput
		info.FixHint = &envelope.FixHint{Flag: "--forge", Valid: forges, Env: []string{"GITHUB_API_URL", "GITLAB_API_URL"}}
	case issuex.IsNotFound(err):
		info.Category = envelope.CategoryInput
	case issuex.IsConflict(err):
		// A write the forge answered but did not make, such as a merge.
		info.Category = envelope.CategoryConflict
	default:
		// A failure before anything was sent.
		info.Category = envelope.CategoryAPI
	}
	return info
}

// classifyFailedRequest sets the category of a failed request: a refused
// credential is auth, a missing or invalid input is input, a conflict is
// conflict, and the forge failing, a rate limit, a timeout of the request, an
// unreachable forge, an unreadable answer and a refused redirect are api.
func (c *call) classifyFailedRequest(info *envelope.ErrorInfo, fe *issuex.Error, err error) {
	switch {
	case fe.Kind == issuex.KindStatus && (fe.Status == http.StatusUnauthorized || fe.Status == http.StatusForbidden):
		info.Category = envelope.CategoryAuth
		info.FixHint = &envelope.FixHint{Env: tokenEnv(c.forge)}
	case issuex.IsNotFound(err):
		info.Category = envelope.CategoryInput
	case issuex.IsConflict(err):
		info.Category = envelope.CategoryConflict
	case fe.Kind == issuex.KindStatus && fe.Status < http.StatusInternalServerError:
		info.Category = envelope.CategoryInput
	default:
		info.Category = envelope.CategoryAPI
	}
}

func forgeName(f issuex.ForgeType) string {
	switch f {
	case issuex.ForgeTypeGitHub:
		return "GitHub"
	case issuex.ForgeTypeGitLab:
		return "GitLab"
	}
	return "the forge"
}

// orList joins items as "a, b or c".
func orList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}
