package config

func Load() error {
	return LoadTo(Params{})
}
