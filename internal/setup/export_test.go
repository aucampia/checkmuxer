package setup

import "net"

// WrapListener has wrap see the local server's connections. Call it between
// Listen and Wait.
func (f *Flow) WrapListener(wrap func(net.Listener) net.Listener) {
	f.listener = wrap(f.listener)
}

var RateLimited = rateLimited
