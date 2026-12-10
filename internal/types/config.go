package types

type Config struct {
	Defaults Defaults
	// Envs is optional: a configuration without environments is valid, so
	// the field must not carry a required tag. An absent envs key in the
	// configuration unmarshals to a nil map, which required would reject.
	Envs     map[string]MoatEnv
	Runtimes map[string]RuntimeSpec
}

type Defaults struct {
	Runtime  string `validate:"required"`
	Runtimes map[string]RuntimeSpec
}
