package cloud

import (
	"fmt"
	"net"
	"net/http"
	"os"

	drygrpc "github.com/safedep/dry/adapters/grpc"
	"github.com/safedep/dry/cloud/internal/apiaddr"
	"google.golang.org/grpc"
)

const (
	defaultControlPlaneAddr = "cloud.safedep.io:443"
	defaultPort             = apiaddr.DefaultPort

	envDataPlaneAddr    = apiaddr.DataPlaneEnv
	envControlPlaneAddr = "SAFEDEP_CLOUD_CONTROL_ADDR"

	tenantIDHeader = "x-tenant-id"

	// insecureTransportEnvVar is the switch of the dry gRPC adapter for a
	// connection without TLS, for local development.
	insecureTransportEnvVar = "INSECURE_GRPC_CLIENT_USE_INSECURE_TRANSPORT"
)

// Client is a connection to SafeDep Cloud.
type Client struct {
	conn *grpc.ClientConn
}

// ClientOption configures the connection of a Client.
type ClientOption func(*clientConfig)

type clientConfig struct {
	dialOptions   []grpc.DialOption
	dataPlaneAddr string
}

// dataPlaneAddrOr returns the address of WithDataPlaneAddr, else fallback.
func (c clientConfig) dataPlaneAddrOr(fallback string) string {
	if c.dataPlaneAddr != "" {
		return c.dataPlaneAddr
	}
	return fallback
}

// WithDialOptions adds gRPC dial options. They are trusted code: an option such
// as WithAuthority or WithContextDialer can send the credentials to another host.
func WithDialOptions(opts ...grpc.DialOption) ClientOption {
	return func(c *clientConfig) {
		c.dialOptions = append(c.dialOptions, opts...)
	}
}

// WithDataPlaneAddr sets the host:port that a data plane client dials, such
// as the DataPlaneAddr of a cloudtarget.Target. It wins over
// SAFEDEP_CLOUD_DATA_ADDR and over the default. An empty addr changes
// nothing, and with two WithDataPlaneAddr options the last one wins.
//
// A control plane client ignores it. So one option slice can serve both
// constructors, and the control plane token never goes to the data plane
// host.
func WithDataPlaneAddr(addr string) ClientOption {
	return func(c *clientConfig) {
		if addr != "" {
			c.dataPlaneAddr = addr
		}
	}
}

// WithKeepalive turns on drygrpc.KeepaliveDialOption for a long-lived connection.
func WithKeepalive() ClientOption {
	return WithDialOptions(drygrpc.KeepaliveDialOption())
}

func buildClientConfig(opts []ClientOption) clientConfig {
	var cfg clientConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

// NewDataPlaneClient creates a connection to api.safedep.io (API key auth).
func NewDataPlaneClient(name string, creds *Credentials) (*Client, error) {
	return NewDataPlaneClientWithOptions(name, creds)
}

// NewDataPlaneClientWithOptions is NewDataPlaneClient with client options.
func NewDataPlaneClientWithOptions(name string, creds *Credentials, opts ...ClientOption) (*Client, error) {
	if creds == nil {
		return nil, fmt.Errorf("%w: credentials are required", ErrMissingCredentials)
	}

	cfg := buildClientConfig(opts)
	if w, ok := creds.Workload(); ok {
		return newWorkloadDataPlaneClient(name, w, cfg)
	}

	apiKey, err := creds.GetAPIKey()
	if err != nil {
		return nil, err
	}

	tenantDomain, err := creds.GetTenantDomain()
	if err != nil {
		return nil, err
	}

	host, port := parseAddr(cfg.dataPlaneAddrOr(apiaddr.DataPlane()))

	headers := http.Header{}
	headers.Set(tenantIDHeader, tenantDomain)

	conn, err := drygrpc.GrpcClient(name, host, port, apiKey, headers, cfg.dialOptions)
	if err != nil {
		return nil, fmt.Errorf("cloud: failed to create data plane connection: %w", err)
	}

	return &Client{conn: conn}, nil
}

// newWorkloadDataPlaneClient connects with a per-RPC credential that
// refreshes, instead of a fixed API key, so the connection outlives one
// workload credential. The credential sends the tenant header itself.
func newWorkloadDataPlaneClient(name string, w *RefreshingWorkloadCredential, cfg clientConfig) (*Client, error) {
	host, port := parseAddr(cfg.dataPlaneAddrOr(apiaddr.DataPlane()))

	perRPC := grpc.WithPerRPCCredentials(&workloadPerRPCCredentials{
		RefreshingWorkloadCredential: w,
		requireTransportSecurity:     !insecureTransport(),
	})

	dopts := append(cfg.dialOptions, perRPC)
	conn, err := drygrpc.GrpcClient(name, host, port, "", http.Header{}, dopts)
	if err != nil {
		return nil, fmt.Errorf("cloud: failed to create data plane connection: %w", err)
	}

	return &Client{conn: conn}, nil
}

// workloadPerRPCCredentials follows the transport of the dry gRPC adapter.
// gRPC refuses a credential that requires transport security on a connection
// without TLS, which the adapter makes when insecureTransportEnvVar is set.
type workloadPerRPCCredentials struct {
	*RefreshingWorkloadCredential
	requireTransportSecurity bool
}

func (c *workloadPerRPCCredentials) RequireTransportSecurity() bool {
	return c.requireTransportSecurity
}

// NewControlPlaneClient creates a connection to cloud.safedep.io (JWT auth).
func NewControlPlaneClient(name string, creds *Credentials) (*Client, error) {
	return NewControlPlaneClientWithOptions(name, creds)
}

// NewControlPlaneClientWithOptions is NewControlPlaneClient with client options.
func NewControlPlaneClientWithOptions(name string, creds *Credentials, opts ...ClientOption) (*Client, error) {
	if creds == nil {
		return nil, fmt.Errorf("%w: credentials are required", ErrMissingCredentials)
	}

	token, err := creds.GetToken()
	if err != nil {
		return nil, err
	}

	tenantDomain, err := creds.GetTenantDomain()
	if err != nil {
		return nil, err
	}

	cfg := buildClientConfig(opts)
	host, port := parseAddr(envOrDefault(envControlPlaneAddr, defaultControlPlaneAddr))

	headers := http.Header{}
	headers.Set(tenantIDHeader, tenantDomain)

	conn, err := drygrpc.GrpcClient(name, host, port, token, headers, cfg.dialOptions)
	if err != nil {
		return nil, fmt.Errorf("cloud: failed to create control plane connection: %w", err)
	}

	return &Client{conn: conn}, nil
}

// Connection returns the underlying gRPC client connection.
func (c *Client) Connection() *grpc.ClientConn {
	return c.conn
}

// Close closes the connection.
func (c *Client) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// parseAddr splits a "host:port" address. If port is missing, defaults to 443.
func parseAddr(addr string) (host, port string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// No port in the address
		return addr, defaultPort
	}
	return host, port
}

func envOrDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func insecureTransport() bool {
	return os.Getenv(insecureTransportEnvVar) == "true"
}
