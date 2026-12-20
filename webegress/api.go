package webegress

import "time"

// The egress gateway's administrative interface. It listens on a Unix socket
// that only the runner has, and wants the token of its token file as a bearer
// token. The runner is its only client: it tells the gateway which service is
// behind which address before that service starts, and passes on what the
// gateway logged to the host.
//
//	GET    /v1/health               Health
//	GET    /v1/services             []Service
//	PUT    /v1/services/{address}   Service (address is Service.Address)
//	DELETE /v1/services/{address}
//	GET    /v1/log?service=ID&limit=N  LogPage, newest first
const (
	PathHealth   = "/v1/health"
	PathServices = "/v1/services"
	PathLog      = "/v1/log"
)

// Ports the gateway listens on inside its own network namespace, where the
// rules of its setup send what services send.
const (
	ProxyPort = 15001 // every TCP connection
	DNSPort   = 15053 // DNS over UDP and TCP, to whichever server
)

// Service is one generation of a service on its egress network.
type Service struct {
	// Address is the service's own address on its egress network: the gateway
	// knows a service by it.
	Address string `json:"address"`
	// Network is the egress network's range (a /29 of the website pool).
	Network    string `json:"network"`
	ServiceID  string `json:"service_id"`
	Generation int    `json:"generation"`
	// Owner is the digest of the account, as on the runner's labels.
	Owner string `json:"owner"`
	Unit  string `json:"unit,omitempty"`
	// Policy is Policy.String().
	Policy string `json:"policy"`
}

// Health is the gateway's state.
type Health struct {
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	Services  int       `json:"services"`
	// Route is the address its default route goes through, as its kernel has
	// it now. Before Docker 28 Docker may move it to a service's network; the
	// runner then puts it back.
	Route string `json:"route,omitempty"`
}

// Reasons something was turned away, or failed.
const (
	// ReasonNowhere: never reached (PlaceNowhere), one of this installation's
	// networks, Docker Desktop's names for the host, or the gateway itself.
	ReasonNowhere = "nowhere"
	// ReasonHostPort: an address of this machine, on a port that the policy
	// does not name (host.go).
	ReasonHostPort = "host_port"
	// ReasonPlatformPort: an address of this machine, on one of
	// PlatformPorts, which no policy opens.
	ReasonPlatformPort = "platform_port"
	// ReasonInside: under a list, a local-network address that no address
	// entry names.
	ReasonInside = "inside"
	// ReasonNotListed: nothing on the list allows it.
	ReasonNotListed = "not_listed"
	// ReasonName: a name that is not on the list was asked for.
	ReasonName = "name_not_listed"
	// ReasonSNI: TLS to a name that is not on the list.
	ReasonSNI = "sni"
	// ReasonNoAddress: a name on the list was answered only with addresses
	// that may not be reached.
	ReasonNoAddress = "no_address"
	// ReasonUnknown: a sender the gateway was not told about.
	ReasonUnknown = "unknown_source"
	// ReasonLimit: too many connections at once.
	ReasonLimit = "limit"
	// ReasonUnreachable: allowed, but the other end did not take the
	// connection.
	ReasonUnreachable = "unreachable"
	// ReasonResolve: allowed, but the name could not be looked up.
	ReasonResolve = "resolve_failed"
)

// Kinds of log entries.
const (
	KindTCP = "tcp"
	KindDNS = "dns"
)

// LogEntry is what happened to the same target, in the same way, within one
// minute: connections or questions, never what was in them.
type LogEntry struct {
	// At is the start of the minute.
	At         time.Time `json:"at"`
	ServiceID  string    `json:"service_id"`
	Generation int       `json:"generation"`
	Kind       string    `json:"kind"`
	// Name is the name asked for (dns), or the one a connection was for (tcp):
	// TLS's server name, else the name whose answer gave the address.
	Name    string `json:"name,omitempty"`
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
	Allowed bool   `json:"allowed"`
	// Reason says why not, or why an allowed connection failed.
	Reason   string `json:"reason,omitempty"`
	Count    int    `json:"count"`
	BytesOut int64  `json:"bytes_out,omitempty"`
	BytesIn  int64  `json:"bytes_in,omitempty"`
}

// Summary adds up a service's entries since a time.
type Summary struct {
	Since    time.Time `json:"since"`
	Allowed  int64     `json:"allowed"`
	Denied   int64     `json:"denied"`
	BytesOut int64     `json:"bytes_out"`
	BytesIn  int64     `json:"bytes_in"`
}

// LogPage is the newest entries of a service, and the last day's sums.
type LogPage struct {
	Entries []LogEntry `json:"entries"`
	Summary Summary    `json:"summary"`
}
