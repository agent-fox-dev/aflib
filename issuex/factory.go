package issuex

func init() {
	RegisterAdapter(ForgeTypeGitHub, newGitHubClient)
	RegisterAdapter(ForgeTypeGitLab, newGitLabClient)
}

// NewWithOptions instantiates a Client based on the provided Options.
func NewWithOptions(o Options) (Client, error) {
	if o.NoOp {
		return NewNoOp(), nil
	}

	// A host that names neither forge is ErrAmbiguousForge, and nothing is
	// sent to it: a credential must not leave for a host that is not yet
	// known to be the forge it belongs to. A self-hosted GitLab is named
	// with GITLAB_API_URL.
	forgeType, resolvedOpts, err := detectForge(o)
	if err != nil {
		return nil, err
	}

	factory, err := adapterFor(forgeType)
	if err != nil {
		return nil, err
	}
	return factory(optionsConfig(forgeType, resolvedOpts))
}
