package model

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

type Model struct {
	HTTP []HTTPListener `json:"http,omitempty"`
	TLS  []TLSListener  `json:"tls,omitempty"`
	TCP  []TCPListener  `json:"tcp,omitempty"`
	UDP  []UDPListener  `json:"tcp,omitempty"`
}

func (m *Model) GetListeners() []Listener {
	var listeners []Listener
	for _, lis := range m.HTTP {
		listeners = append(listeners, &lis)
	}
	for _, lis := range m.TLS {
		listeners = append(listeners, &lis)
	}
	return listeners
}

type Listener interface {
	GetSources() []FullyQualifiedResource
	GetPort() uint32
	GetAnnotations() map[string]string
	GetLabels() map[string]string
}

type FullyQualifiedResource struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Group     string `json:"group,omitempty"`
	Version   string `json:"version,omitempty"`
	Kind      string `json:"kind,omitempty"`
	UID       string `json:"uuid,omitempty"`
}

type TLSSecret struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

type Service struct {
	Type             string  `json:"serviceType,omitempty"`
	InsecureNodePort *uint32 `json:"insecureNodePort,omitempty"`
	SecureNodePort   *uint32 `json:"secureNodePort,omitempty"`
}

type StringMatch struct {
	Prefix string
	Exact  string
	Regex  string
}

func (sm StringMatch) String() string {
	sb := strings.Builder{}
	if sm.Prefix != "" {
		sb.WriteString("prefix:")
		sb.WriteString(sm.Prefix)
	} else if sm.Exact != "" {
		sb.WriteString("exact:")
		sb.WriteString(sm.Exact)
	} else if sm.Regex != "" {
		sb.WriteString("regex:")
		sb.WriteString(sm.Regex)
	}
	return sb.String()
}

type KeyValueMatch struct {
	Key   string
	Match StringMatch
}

func (kv KeyValueMatch) String() string {
	sb := strings.Builder{}
	sb.WriteString("kv:")
	sb.WriteString(kv.Key)
	sb.WriteString(":")
	sb.WriteString(kv.Match.String())
	return sb.String()
}

type Header struct {
	Name  string
	Value string
}

type HttpHeaderFilter struct {
	HeadersToAdd    []Header
	HeadersToSet    []Header
	HeadersToRemove []string
}

type BackendHttpFilter struct {
	Name                   string            `json:"name,omitempty"`
	RequestHeaderFilter    *HttpHeaderFilter `json:"request_header_filter,omitempty"`
	ResponseHeaderModifier *HttpHeaderFilter `json:"response_header_modifier,omitempty"`
}

type DirectResponse struct {
	StatusCode int
	Body       string
}

type HTTPRoute struct {
	Name               string               `json:"name,omitempty"`
	Source             string               `json:"-"`
	SourceRule         int                  `json:"-"`
	Hostnames          []string             `json:"hostnames,omitempty"`
	PathMatch          StringMatch          `json:"path_match,omitempty"`
	HeadersMatch       []KeyValueMatch      `json:"headers_match,omitempty"`
	QueryParamsMatch   []KeyValueMatch      `json:"query_params_match,omitempty"`
	Method             *string              `json:"method,omitempty"`
	Backends           []Backend            `json:"backends,omitempty"`
	BackendHttpFilters []*BackendHttpFilter `json:"backend_http_filters,omitempty"`
	DirectResponse     *DirectResponse      `json:"direct_response,omitempty"`

	ResponseHeaderMatch    *HttpHeaderFilter `json:"response_header_match,omitempty"`
	ResponseHeaderModifier *HttpHeaderFilter `json:"response_header_modifier,omitempty"`
	RequestHeaderFilter    *HttpHeaderFilter `json:"request_header_filter,omitempty"`

	RequestRedirect *HTTPRequestRedirectFilter `json:"requestRedirect,omitempty"`

	Rewrite *HTTPURLRewriteFilter `json:"rewrite,omitempty"`

	RequestMirrors []*HttpRequestMirror `json:"request_mirrors,omitempty"`
	CORS           *HTTPCORSFilter      `json:"cors,omitempty"`
	IsGRPC         bool                 `json:"is_grpc,omitempty"`
	Timeout        Timeout              `json:"timeout,omitempty"`
}

type HTTPCORSFilter struct {
	AllowOrigins     []string
	AllowCredentials bool
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	MaxAge           int32
}

func (m *Model) IsCORSFilterConfigured() bool {
	for _, listener := range m.HTTP {
		for _, route := range listener.Routes {
			if route.CORS != nil {
				return true
			}
		}
	}
	return false
}

type Timeout struct {
	Request *time.Duration `json:"request,omitempty"`
	Backend *time.Duration `json:"backend,omitempty"`
}

type HttpRequestMirror struct {
	Backend *Backend `json:"backend,omitempty"`
	Percent *int32   `json:"percent,omitempty"`
}

type HTTPRequestRedirectFilter struct {
	Scheme     *string      `json:"scheme,omitempty"`
	Hostname   *string      `json:"hostname,omitempty"`
	Path       *StringMatch `json:"path,omitempty"`
	Port       *int32       `json:"port,omitempty"`
	StatusCode *int         `json:"status_code,omitempty"`
}

type HTTPURLRewriteFilter struct {
	HostName *string      `json:"hostname,omitempty"`
	Path     *StringMatch `json:"path,omitempty"`
}

type Infrastructure struct {
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type HTTPListener struct {
	Name                     string                   `json:"name,omitempty"`
	Sources                  []FullyQualifiedResource `json:"sources,omitempty"`
	Address                  string                   `json:"address,omitempty"`
	Port                     uint32                   `json:"port,omitempty"`
	Hostname                 string                   `json:"hostname,omitempty"`
	TLS                      []TLSSecret              `json:"tls,omitempty"`
	Routes                   []HTTPRoute              `json:"routes,omitempty"`
	Service                  *Service                 `json:"service,omitempty"`
	Infrastructure           *Infrastructure          `json:"infrastructure,omitempty"`
	ForceHTTPtoHTTPSRedirect bool                     `json:"force_http_to_https_redirect,omitempty"`
}

// GetAnnotation implements Listener.
func (h *HTTPListener) GetAnnotations() map[string]string {
	if h.Infrastructure != nil {
		return h.Infrastructure.Annotations
	}
	return nil
}

// GetLabels implements Listener.
func (h *HTTPListener) GetLabels() map[string]string {
	if h.Infrastructure != nil {
		return h.Infrastructure.Labels
	}
	return nil
}

// GetPort implements Listener.
func (h *HTTPListener) GetPort() uint32 {
	return h.Port
}

// GetSources implements Listener.
func (h *HTTPListener) GetSources() []FullyQualifiedResource {
	return h.Sources
}

type TLSListener struct {
	Name           string                   `json:"name,omitempty"`
	Sources        []FullyQualifiedResource `json:"sources,omitempty"`
	Address        string                   `json:"address,omitempty"`
	Port           uint32                   `json:"port,omitempty"`
	Hostname       string                   `json:"hostname,omitempty"`
	Routes         []TLSRoute               `json:"routes,omitempty"`
	Service        *Service                 `json:"service,omitempty"`
	Infrastructure *Infrastructure          `json:"infrastructure,omitempty"`
}

// GetAnnotation implements Listener.
func (t *TLSListener) GetAnnotations() map[string]string {
	if t.Infrastructure != nil {
		return t.Infrastructure.Annotations
	}
	return nil
}

// GetLabels implements Listener.
func (t *TLSListener) GetLabels() map[string]string {
	if t.Infrastructure != nil {
		return t.Infrastructure.Labels
	}
	return nil
}

// GetPort implements Listener.
func (t *TLSListener) GetPort() uint32 {
	return t.Port
}

// GetSources implements Listener.
func (t *TLSListener) GetSources() []FullyQualifiedResource {
	return t.Sources
}

type BackendPort struct {
	Port uint32 `json:"port,omitempty"`
	Name string `json:"name,omitempty"`
}

type Backend struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`

	Port        *BackendPort `json:"port,omitempty"`
	Weight      *int32       `json:"weight,omitempty"`
	TLS         *BackendTLS  `json:"tls,omitempty"`
	AppProtocol string       `json:"appProtocol,omitempty"`
}

// BackendTLS contains the upstream TLS settings derived from a BackendTLSPolicy.
type BackendTLS struct {
	SNI              string `json:"sni,omitempty"`
	ValidationSecret string `json:"validationSecret,omitempty"`
}

type TLSRoute struct {
	Name      string    `json:"name,omitempty"`
	Hostnames []string  `json:"hostnames,omitempty"`
	Backends  []Backend `json:"backends,omitempty"`
}

func (b *BackendPort) GetPort() string {
	if b.Port != 0 {
		return strconv.Itoa(int(b.Port))
	}
	return b.Name
}

func (r *HTTPRoute) GetMatchKey() string {
	sb := strings.Builder{}

	if r.Method != nil {
		sb.WriteString("method:")
		sb.WriteString(*r.Method)
		sb.WriteString("|")
	}

	sb.WriteString("path:")
	sb.WriteString(r.PathMatch.String())
	sb.WriteString("|")

	sort.Slice(r.HeadersMatch, func(i, j int) bool {
		return r.HeadersMatch[i].String() < r.HeadersMatch[j].String()
	})
	for _, hm := range r.HeadersMatch {
		sb.WriteString("header:")
		sb.WriteString(hm.String())
		sb.WriteString("|")
	}

	sort.Slice(r.QueryParamsMatch, func(i, j int) bool {
		return r.QueryParamsMatch[i].String() < r.QueryParamsMatch[j].String()
	})
	for _, qm := range r.QueryParamsMatch {
		sb.WriteString("query:")
		sb.WriteString(qm.String())
		sb.WriteString("|")
	}

	return sb.String()
}

type TCPListener struct {
	Name           string                   `json:"name"`
	Port           uint32                   `json:"port"`
	Sources        []FullyQualifiedResource `json:"sources,omitempty"`
	Routes         []TCPRoute               `json:"routes,omitempty"`
	Infrastructure *Infrastructure          `json:"infrastructure,omitempty"`
}

type TCPRoute struct {
	Backends []Backend `json:"backends,omitempty"`
}

type UDPListener struct {
	Name           string                   `json:"name"`
	Port           uint32                   `json:"port"`
	Sources        []FullyQualifiedResource `json:"sources,omitempty"`
	Routes         []UDPRoute               `json:"routes,omitempty"`
	Infrastructure *Infrastructure          `json:"infrastructure,omitempty"`
}

type UDPRoute struct {
	Backends []Backend `json:"backends,omitempty"`
}
