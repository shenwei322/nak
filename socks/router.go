package socks

// Router decides where a destination goes before the listener's own region is
// used. It exists so the full build can apply rules while the relay stays unaware
// that rules exist (ADR-010, B2).
//
// The lite build never installs one, so every connection uses the listener's
// region and the relay path carries no branch beyond a nil check.
type Router interface {
	// Route returns the region to forward through, or direct when this host
	// should dial the destination itself. An empty region with direct false means
	// no rule matched and the listener's region stands.
	Route(destination string) (region string, direct bool)
}
