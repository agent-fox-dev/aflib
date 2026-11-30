package issuex

// GitHub and GitLab are registered like any other forge, in this order, which
// is the order Forges lists them in.
func init() {
	Register(githubForge())
	Register(gitlabForge())
}
