package bender

type Ownership uint8

const (
	ContainerOwned Ownership = iota
	ExternallyOwned
)

func (o Ownership) String() string {
	switch o {
	case ContainerOwned:
		return "container"
	case ExternallyOwned:
		return "external"
	default:
		return "unknown"
	}
}
