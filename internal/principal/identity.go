// Package principal identifies an authenticated account at a trusted channel.
package principal

type Identity struct{ Channel, Subject string }
type Binding struct {
	Agent string
	Identity
}
