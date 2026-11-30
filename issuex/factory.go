package issuex

func init() {
	RegisterAdapter(ForgeTypeGitHub, newGitHubClient)
	RegisterAdapter(ForgeTypeGitLab, newGitLabClient)
}
