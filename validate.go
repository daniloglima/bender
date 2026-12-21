package bender

type validateKey struct {
	key         Key
	hasConsumer bool
	kind        Lifetime
	domain      string
	partitioned bool
}

func (c *Container) Validate() error {
	if c == nil || c.runtime == nil || c.runtime.graph == nil {
		return nil
	}
	return c.runtime.graph.validationErr
}

func dependenciesOf(p Provider) []Key {
	fp, ok := p.(*funcProvider)
	if !ok {
		return nil
	}
	deps := make([]Key, 0, fp.fnType.NumIn())
	for i := 0; i < fp.fnType.NumIn(); i++ {
		deps = append(deps, keyOfType(fp.fnType.In(i), ""))
	}
	return deps
}
