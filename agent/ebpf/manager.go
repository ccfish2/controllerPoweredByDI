// Package ebpf loads the CO-RE TC programs and translates complete node snapshots
// into generation-switched kernel maps.
package ebpf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"runtime"
	"sort"
	"sync"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/rlimit"
	"github.com/vishvananda/netlink"
	networkingv1 "k8s.io/api/networking/v1"
)

const (
	defaultObjectPath       = "/usr/lib/dolphin/dolphin_bpfel.o"
	defaultPinPath          = "/sys/fs/bpf/dolphin"
	filterPriority          = 49152
	maxRulesPerEndpoint     = 256
	maxRulesTotal           = 16384
	dirIngress              = 1
	dirEgress               = 2
	tierAdmin               = 0
	tierStandard            = 1
	tierBaseline            = 2
	actionAllow             = 1
	actionDeny              = 2
	actionPass              = 3
	endpointIngressIsolated = 1
)

type ipKey struct {
	Generation uint32
	Family     uint32
	Addr       [16]byte
}
type ruleKey struct {
	Endpoint ipKey
	Index    uint32
}
type endpointValue struct{ Flags uint32 }
type ruleValue struct {
	Peer        [16]byte
	Family      uint32
	PeerPrefix  uint32
	Direction   uint32
	Tier        uint32
	Priority    uint32
	PolicyOrder uint32
	RuleIndex   uint32
	Protocol    uint32
	PortStart   uint32
	PortEnd     uint32
	Action      uint32
}
type compiledRule struct {
	value ruleValue
}

type Manager struct {
	ObjectPath    string
	PinPath       string
	mu            sync.Mutex
	collection    *ebpf.Collection
	endpoints     *ebpf.Map
	rules         *ebpf.Map
	counts        *ebpf.Map
	active        *ebpf.Map
	attached      map[int]struct{}
	monitorCancel context.CancelFunc
	monitorWG     sync.WaitGroup
}

func NewManager() *Manager {
	object := os.Getenv("EBPF_OBJECT_PATH")
	if object == "" {
		object = defaultObjectPath
	}
	pin := os.Getenv("EBPF_PIN_PATH")
	if pin == "" {
		pin = defaultPinPath
	}
	return &Manager{ObjectPath: object, PinPath: pin, attached: make(map[int]struct{})}
}

func (m *Manager) Apply(ctx context.Context, config sharednp.NodePolicyConfig) error {
	slog.Info("eBPF policy apply started",
		"node", config.NodeName,
		"revision", config.Revision,
		"policies", len(config.Policies),
	)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePolicySnapshot(config); err != nil {
		slog.Error("eBPF policy snapshot validation failed", "error", err)
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		slog.Error("eBPF collection initialization failed", "error", err)
		return err
	}
	// Install the new generation before attaching newly discovered veths. The
	// active map swap is atomic; any newly attached hook therefore sees policy.
	if err := m.installSnapshot(ctx, config); err != nil {
		slog.Error("eBPF policy snapshot installation failed", "error", err)
		return err
	}
	if err := m.syncLinksLocked(); err != nil {
		slog.Error("eBPF TC link reconciliation failed", "error", err)
		return err
	}
	m.startLinkMonitorLocked()
	slog.Info("eBPF policy apply completed",
		"node", config.NodeName,
		"revision", config.Revision,
		"attached_veths", len(m.attached),
	)
	return nil
}

func (m *Manager) syncLinksLocked() error {
	links, err := podVethLinks()
	if err != nil {
		return err
	}
	current := make(map[int]struct{}, len(links))
	for _, link := range links {
		index := link.Attrs().Index
		current[index] = struct{}{}
		if _, ok := m.attached[index]; !ok {
			slog.Info("attaching eBPF TC programs to workload veth",
				"interface", link.Attrs().Name,
				"ifindex", index,
			)
			if err := attachPair(link, m.collection.Programs["dolphin_ingress"], m.collection.Programs["dolphin_egress"]); err != nil {
				return fmt.Errorf("attach TC programs to %s (ifindex %d): %w", link.Attrs().Name, index, err)
			}
			m.attached[index] = struct{}{}
		}
	}
	stale := make([]int, 0)
	for index := range m.attached {
		if _, ok := current[index]; !ok {
			stale = append(stale, index)
		}
	}
	sort.Ints(stale)
	for _, index := range stale {
		if err := deleteOwnedFilters(index); err != nil {
			return fmt.Errorf("detach stale TC filters from ifindex %d: %w", index, err)
		}
		delete(m.attached, index)
	}
	return nil
}

func (m *Manager) startLinkMonitorLocked() {
	if m.monitorCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.monitorCancel = cancel
	m.monitorWG.Add(1)
	go func() {
		defer m.monitorWG.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.mu.Lock()
				err := m.syncLinksLocked()
				m.mu.Unlock()
				if err != nil {
					slog.Default().Error("eBPF workload veth reconciliation failed", "error", err)
				}
			}
		}
	}()
}

func validatePolicySnapshot(config sharednp.NodePolicyConfig) error {
	for _, p := range config.Policies {
		switch p.Source {
		case "", "KubernetesNetworkPolicy", "Admin", "Baseline":
		default:
			return fmt.Errorf("unsupported policy source %q (%s)", p.Source, p.Name)
		}
		for _, pt := range p.PolicyTypes {
			if pt == networkingv1.PolicyTypeEgress {
				return fmt.Errorf("Kubernetes NetworkPolicy egress enforcement is not supported yet (%s/%s)", p.Namespace, p.Name)
			}
			if pt != networkingv1.PolicyTypeIngress {
				return fmt.Errorf("unsupported NetworkPolicy type %q (%s/%s)", pt, p.Namespace, p.Name)
			}
		}
		if p.Source == "" || p.Source == "KubernetesNetworkPolicy" {
			if len(p.Egress) > 0 && len(p.PolicyTypes) == 0 {
				return fmt.Errorf("Kubernetes NetworkPolicy egress rules are not supported yet (%s/%s)", p.Namespace, p.Name)
			}
			if len(p.Ingress) > 0 && len(p.CompiledIngress) == 0 {
				return fmt.Errorf("policy %s/%s contains uncompiled ingress rules", p.Namespace, p.Name)
			}
		}
	}
	return nil
}

func (m *Manager) installSnapshot(ctx context.Context, config sharednp.NodePolicyConfig) error {
	var zero, oldGen uint32
	if err := m.active.Lookup(&zero, &oldGen); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
		return fmt.Errorf("read active eBPF generation: %w", err)
	}
	newGen := oldGen + 1
	if newGen == 0 {
		newGen = 1
	}
	endpoints, rulesByEndpoint, err := compileSnapshot(config, newGen)
	if err != nil {
		return err
	}

	totalRules := 0
	for _, rules := range rulesByEndpoint {
		if len(rules) > maxRulesPerEndpoint {
			return fmt.Errorf("endpoint requires %d eBPF rules; maximum is %d", len(rules), maxRulesPerEndpoint)
		}
		totalRules += len(rules)
	}
	slog.Info("eBPF policy snapshot compiled",
		"node", config.NodeName,
		"revision", config.Revision,
		"generation", newGen,
		"endpoint_count", len(endpoints),
		"rule_count", totalRules,
	)
	if totalRules > maxRulesTotal {
		return fmt.Errorf("snapshot requires %d eBPF rules; maximum is %d", totalRules, maxRulesTotal)
	}

	// A previous failed attempt may have left an inactive partial generation.
	if err := m.deleteGeneration(newGen); err != nil {
		return fmt.Errorf("clean incomplete policy generation %d: %w", newGen, err)
	}
	// Retain two old generations so packets already executing a TC program
	// cannot race with immediate deletion after the active-generation swap.
	if oldGen > 2 {
		if err := m.deleteGeneration(oldGen - 2); err != nil {
			return fmt.Errorf("clean stale policy generation %d: %w", oldGen-2, err)
		}
	}

	// Populate a new generation while packets continue using the old one.
	for key, value := range endpoints {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.endpoints.Update(key, value, ebpf.UpdateAny); err != nil {
			return fmt.Errorf("write endpoint map: %w", err)
		}
	}
	for endpoint, endpointRules := range rulesByEndpoint {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := uint32(len(endpointRules))
		for i, rule := range endpointRules {
			key := ruleKey{Endpoint: endpoint, Index: uint32(i)}
			if err := m.rules.Update(key, rule.value, ebpf.UpdateAny); err != nil {
				return fmt.Errorf("write policy rule for endpoint %v index %d: %w", endpoint.Addr, i, err)
			}
		}
		if count > 0 {
			if err := m.counts.Update(endpoint, count, ebpf.UpdateAny); err != nil {
				return fmt.Errorf("write endpoint rule count: %w", err)
			}
		}
	}
	if err := m.active.Update(zero, newGen, ebpf.UpdateAny); err != nil {
		return fmt.Errorf("activate eBPF policy generation: %w", err)
	}
	// Previous generations are retained temporarily and reclaimed on a later
	// successful reconcile.
	return nil
}

func (m *Manager) deleteGeneration(gen uint32) error {
	var endpointKeys []ipKey
	var ek ipKey
	var ev endpointValue
	it := m.endpoints.Iterate()
	for it.Next(&ek, &ev) {
		if ek.Generation == gen {
			endpointKeys = append(endpointKeys, ek)
		}
	}
	if err := it.Err(); err != nil {
		return fmt.Errorf("iterate endpoint map: %w", err)
	}
	for _, key := range endpointKeys {
		if err := m.endpoints.Delete(key); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return fmt.Errorf("delete endpoint entry: %w", err)
		}
	}

	var ruleKeys []ruleKey
	var rk ruleKey
	var rv ruleValue
	rit := m.rules.Iterate()
	for rit.Next(&rk, &rv) {
		if rk.Endpoint.Generation == gen {
			ruleKeys = append(ruleKeys, rk)
		}
	}
	if err := rit.Err(); err != nil {
		return fmt.Errorf("iterate rule map: %w", err)
	}
	for _, key := range ruleKeys {
		if err := m.rules.Delete(key); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return fmt.Errorf("delete rule entry: %w", err)
		}
	}
	var countKeys []ipKey
	var ck ipKey
	var cv uint32
	cit := m.counts.Iterate()
	for cit.Next(&ck, &cv) {
		if ck.Generation == gen {
			countKeys = append(countKeys, ck)
		}
	}
	if err := cit.Err(); err != nil {
		return fmt.Errorf("iterate rule-count map: %w", err)
	}
	for _, key := range countKeys {
		if err := m.counts.Delete(key); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return fmt.Errorf("delete rule count: %w", err)
		}
	}
	return nil
}

func compileSnapshot(config sharednp.NodePolicyConfig, generation uint32) (map[ipKey]endpointValue, map[ipKey][]compiledRule, error) {
	endpoints := make(map[ipKey]endpointValue)
	rules := make(map[ipKey][]compiledRule)
	addEndpoint := func(raw string, isolated bool) error {
		key, err := makeIPKey(raw, generation)
		if err != nil {
			return err
		}
		v := endpoints[key]
		if isolated {
			v.Flags |= endpointIngressIsolated
		}
		endpoints[key] = v
		return nil
	}
	addRule := func(endpoint, peer string, peerPrefix int, direction, tier int, priority int32, ruleIndex int, proto string, port, endPort int32, action int, policyOrder int) error {
		ep, err := makeIPKey(endpoint, generation)
		if err != nil {
			return err
		}
		family := ep.Family
		var peerBytes [16]byte
		prefix := peerPrefix
		if peer == "*" {
			prefix = 0
		} else {
			ip, network, parseErr := net.ParseCIDR(peer)
			if parseErr == nil {
				ones, bits := network.Mask.Size()
				prefix = ones
				if (bits == 32 && family != 4) || (bits == 128 && family != 6) {
					return nil
				}
				if bits == 32 {
					copy(peerBytes[:4], ip.To4())
				} else {
					copy(peerBytes[:], ip.To16())
				}
			} else {
				parsed := net.ParseIP(peer)
				if parsed == nil {
					return fmt.Errorf("invalid peer IP/CIDR %q", peer)
				}
				if v4 := parsed.To4(); v4 != nil {
					if family != 4 {
						return nil
					}
					copy(peerBytes[:4], v4)
					prefix = 32
				} else {
					if family != 6 {
						return nil
					}
					copy(peerBytes[:], parsed.To16())
					prefix = 128
				}
			}
		}
		protocol := uint32(0)
		switch proto {
		case "", "all":
		case "TCP":
			protocol = 6
		case "UDP":
			protocol = 17
		default:
			return fmt.Errorf("unsupported L4 protocol %q", proto)
		}
		start, end := uint32(0), uint32(0)
		if port > 0 {
			start = uint32(port)
			end = uint32(port)
			if endPort > 0 {
				end = uint32(endPort)
			}
		}
		if start > 65535 || end > 65535 || (end > 0 && end < start) {
			return fmt.Errorf("invalid port range %d-%d", start, end)
		}
		rules[ep] = append(rules[ep], compiledRule{value: ruleValue{Peer: peerBytes, Family: family, PeerPrefix: uint32(prefix), Direction: uint32(direction), Tier: uint32(tier), Priority: uint32(priority), PolicyOrder: uint32(policyOrder), RuleIndex: uint32(ruleIndex), Protocol: protocol, PortStart: start, PortEnd: end, Action: uint32(action)}})
		return nil
	}

	for policyOrder, p := range config.Policies {
		dsts := selectedPodIPs(p.SelectedPods)
		switch p.Source {
		case "", "KubernetesNetworkPolicy":
			isolated := len(p.PolicyTypes) == 0
			for _, pt := range p.PolicyTypes {
				if pt == networkingv1.PolicyTypeIngress {
					isolated = true
				}
			}
			if !isolated {
				continue
			}
			for _, dst := range dsts {
				if err := addEndpoint(dst, true); err != nil {
					return nil, nil, err
				}
			}
			for ri, rule := range p.CompiledIngress {
				peers := rule.FromIPs
				if rule.FromAll {
					peers = []string{"*"}
				}
				if len(peers) == 0 {
					continue
				}
				ports := rule.Ports
				if len(ports) == 0 {
					ports = []sharednp.CompiledPort{{Protocol: "all"}}
				}
				for _, dst := range dsts {
					for _, peer := range peers {
						for _, port := range ports {
							if err := addRule(dst, peer, 0, dirIngress, tierStandard, 0, ri, port.Protocol, port.Port, port.EndPort, actionAllow, policyOrder); err != nil {
								return nil, nil, err
							}
						}
					}
				}
			}
		case "Admin", "Baseline":
			tier := tierAdmin
			if p.Source == "Baseline" {
				tier = tierBaseline
			}
			for _, dst := range dsts {
				if err := addEndpoint(dst, false); err != nil {
					return nil, nil, err
				}
			}
			for _, directionRules := range []struct {
				dir   int
				rules []sharednp.CompiledAdminRule
			}{{dirIngress, p.AdminIngress}, {dirEgress, p.AdminEgress}} {
				for _, r := range directionRules.rules {
					action := actionAllow
					switch r.Action {
					case "Accept":
						action = actionAllow
					case "Deny":
						action = actionDeny
					case "Pass":
						action = actionPass
					default:
						return nil, nil, fmt.Errorf("unsupported admin action %q", r.Action)
					}
					peers := r.Peers
					if r.AllPeers {
						peers = []string{"*"}
					}
					for _, dst := range dsts {
						for _, peer := range peers {
							ports := append([]sharednp.CompiledPort(nil), r.Ports...)
							if directionRules.dir == dirEgress && r.HasNamedPorts {
								ports = append(ports, r.PeerPorts[peer]...)
								if len(ports) == 0 {
									continue // This peer does not expose the named destination port.
								}
							}
							if len(ports) == 0 {
								ports = []sharednp.CompiledPort{{Protocol: "all"}}
							}
							for _, port := range ports {
								if err := addRule(dst, peer, 0, directionRules.dir, tier, p.Priority, r.RuleIndex, port.Protocol, port.Port, port.EndPort, action, policyOrder); err != nil {
									return nil, nil, err
								}
							}
						}
					}
				}
			}
		default:
			return nil, nil, fmt.Errorf("unsupported policy source %q", p.Source)
		}
	}
	for endpoint := range rules {
		sort.SliceStable(rules[endpoint], func(i, j int) bool {
			a, b := rules[endpoint][i].value, rules[endpoint][j].value
			if a.Tier != b.Tier {
				return a.Tier < b.Tier
			}
			if a.Priority != b.Priority {
				return a.Priority < b.Priority
			}
			if a.PolicyOrder != b.PolicyOrder {
				return a.PolicyOrder < b.PolicyOrder
			}
			if a.RuleIndex != b.RuleIndex {
				return a.RuleIndex < b.RuleIndex
			}
			if a.Direction != b.Direction {
				return a.Direction < b.Direction
			}
			return a.Family < b.Family
		})
	}
	return endpoints, rules, nil
}

func makeIPKey(raw string, generation uint32) (ipKey, error) {
	ip := net.ParseIP(raw)
	if ip == nil {
		return ipKey{}, fmt.Errorf("invalid endpoint IP %q", raw)
	}
	key := ipKey{Generation: generation}
	if v4 := ip.To4(); v4 != nil {
		key.Family = 4
		copy(key.Addr[:4], v4)
	} else {
		key.Family = 6
		copy(key.Addr[:], ip.To16())
	}
	return key, nil
}
func selectedPodIPs(pods []sharednp.PodReference) []string {
	var out []string
	for _, p := range pods {
		for _, raw := range append([]string{p.PodIP}, p.PodIPs...) {
			if ip := net.ParseIP(raw); ip != nil {
				out = append(out, ip.String())
			}
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return out
	}
	n := out[:1]
	for _, s := range out[1:] {
		if s != n[len(n)-1] {
			n = append(n, s)
		}
	}
	return n
}

func (m *Manager) load() error {
	if m.collection != nil {
		return nil
	}

	info, err := os.Stat(m.ObjectPath)
	if err != nil {
		return fmt.Errorf("CO-RE eBPF object %q unavailable: %w", m.ObjectPath, err)
	}
	sum, err := hashFile(m.ObjectPath)
	if err != nil {
		return fmt.Errorf("hash CO-RE eBPF object %q: %w", m.ObjectPath, err)
	}
	slog.Info("eBPF object found",
		"path", m.ObjectPath,
		"size_bytes", info.Size(),
		"sha256", sum,
		"process_arch", runtime.GOARCH,
		"pin_path", m.PinPath,
	)

	spec, err := ebpf.LoadCollectionSpec(m.ObjectPath)
	if err != nil {
		return fmt.Errorf("read CO-RE object: %w", err)
	}
	for _, name := range []string{"dolphin_ingress", "dolphin_egress"} {
		prog := spec.Programs[name]
		if prog == nil {
			return fmt.Errorf("CO-RE object missing program %s", name)
		}
		slog.Info("eBPF program spec",
			"name", name,
			"type", prog.Type,
			"instructions", len(prog.Instructions),
			"license", spec.License,
		)
	}
	for _, name := range []string{"endpoints", "rules", "rule_counts", "active_generation"} {
		mp := spec.Maps[name]
		if mp == nil {
			return fmt.Errorf("CO-RE object missing map %s", name)
		}
		slog.Info("eBPF map spec",
			"name", name,
			"type", mp.Type,
			"key_size", mp.KeySize,
			"value_size", mp.ValueSize,
			"max_entries", mp.MaxEntries,
			"pinning", mp.Pinning,
		)
	}

	if err := os.MkdirAll(m.PinPath, 0700); err != nil {
		return fmt.Errorf("create BPF pin directory: %w", err)
	}
	if err := rlimit.RemoveMemlock(); err != nil {
		return fmt.Errorf("remove memlock limit: %w", err)
	}

	replacements := map[string]*ebpf.Map{}
	for name := range spec.Maps {
		path := m.PinPath + "/" + name
		if _, e := os.Stat(path); e == nil {
			pinned, e := ebpf.LoadPinnedMap(path, nil)
			if e != nil {
				return fmt.Errorf("open pinned map %s: %w", path, e)
			}
			replacements[name] = pinned
			slog.Info("reusing pinned eBPF map", "name", name, "path", path)
		} else if !errors.Is(e, os.ErrNotExist) {
			for _, v := range replacements {
				v.Close()
			}
			return fmt.Errorf("stat pinned map %s: %w", path, e)
		}
	}

	programOptions := ebpf.ProgramOptions{
		LogLevel:     ebpf.LogLevelInstruction,
		LogSizeStart: 16 * 1024 * 1024,
	}
	disableVerifierLog := os.Getenv("EBPF_DISABLE_VERIFIER_LOG") == "1" ||
		os.Getenv("EBPF_DISABLE_VERIFIER_LOG") == "true"
	if disableVerifierLog {
		// Diagnostic switch: bypasses the verifier log buffer entirely. This
		// isolates verifier-log handling from the actual BPF_PROG_LOAD request.
		programOptions.LogDisabled = true
	}
	slog.Info("loading eBPF collection",
		"verifier_log_disabled", disableVerifierLog,
		"verifier_log_level", programOptions.LogLevel,
		"verifier_log_size_start", programOptions.LogSizeStart,
		"map_replacements", len(replacements),
	)

	coll, err := ebpf.NewCollectionWithOptions(spec, ebpf.CollectionOptions{
		Maps:            ebpf.MapOptions{PinPath: m.PinPath},
		MapReplacements: replacements,
		Programs:        programOptions,
	})
	if err != nil {
		for _, v := range replacements {
			v.Close()
		}
		return fmt.Errorf("load CO-RE collection (check BPF capabilities, BTF, and verifier log compatibility): %w", err)
	}
	for _, v := range replacements {
		v.Close()
	}
	m.collection = coll
	m.endpoints = coll.Maps["endpoints"]
	m.rules = coll.Maps["rules"]
	m.counts = coll.Maps["rule_counts"]
	m.active = coll.Maps["active_generation"]
	slog.Info("eBPF collection loaded successfully",
		"programs", len(coll.Programs),
		"maps", len(coll.Maps),
	)
	return nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func podVethLinks() ([]netlink.Link, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, fmt.Errorf("list host links: %w", err)
	}
	out := make([]netlink.Link, 0)
	for _, link := range links {
		if link.Attrs() != nil && link.Type() == "veth" {
			out = append(out, link)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Attrs().Index < out[j].Attrs().Index })
	return out, nil
}
func attachPair(link netlink.Link, ingress, egress *ebpf.Program) error {
	attrs := netlink.QdiscAttrs{LinkIndex: link.Attrs().Index, Handle: netlink.MakeHandle(0xffff, 0), Parent: netlink.HANDLE_CLSACT}
	if err := netlink.QdiscAdd(&netlink.Clsact{QdiscAttrs: attrs}); err != nil {
		existing, listErr := netlink.QdiscList(link)
		found := false
		if listErr == nil {
			for _, q := range existing {
				if _, ok := q.(*netlink.Clsact); ok {
					found = true
					break
				}
			}
		}
		if !found {
			return fmt.Errorf("create clsact: %w", err)
		}
	}
	if err := addOwnedFilter(link, netlink.HANDLE_MIN_INGRESS, ingress, "dolphin_in"); err != nil {
		return err
	}
	if err := addOwnedFilter(link, netlink.HANDLE_MIN_EGRESS, egress, "dolphin_out"); err != nil {
		_ = deleteOwnedFilters(link.Attrs().Index)
		return err
	}
	return nil
}
func addOwnedFilter(link netlink.Link, parent uint32, program *ebpf.Program, name string) error {
	attrs := netlink.FilterAttrs{LinkIndex: link.Attrs().Index, Parent: parent, Handle: netlink.MakeHandle(1, 0), Priority: filterPriority, Protocol: 0x0300}
	filter := &netlink.BpfFilter{FilterAttrs: attrs, Fd: program.FD(), Name: name, DirectAction: true}
	if err := netlink.FilterAdd(filter); err != nil {
		existing, listErr := netlink.FilterList(link, parent)
		if listErr != nil {
			return fmt.Errorf("list TC filters: %w", listErr)
		}
		for _, item := range existing {
			bpf, ok := item.(*netlink.BpfFilter)
			if ok && bpf.Priority == filterPriority && (bpf.Name == "dolphin_in" || bpf.Name == "dolphin_out") {
				if e := netlink.FilterDel(item); e != nil {
					return fmt.Errorf("replace owned TC filter: %w", e)
				}
			}
		}
		if retry := netlink.FilterAdd(filter); retry != nil {
			return fmt.Errorf("attach %s TC filter: %w", name, retry)
		}
	}
	return nil
}
func deleteOwnedFilters(index int) error {
	link, err := netlink.LinkByIndex(index)
	if err != nil {
		return nil
	}
	var first error
	for _, parent := range []uint32{netlink.HANDLE_MIN_INGRESS, netlink.HANDLE_MIN_EGRESS} {
		filters, e := netlink.FilterList(link, parent)
		if e != nil {
			if first == nil {
				first = e
			}
			continue
		}
		for _, f := range filters {
			b, ok := f.(*netlink.BpfFilter)
			if ok && (b.Name == "dolphin_in" || b.Name == "dolphin_out") {
				if e := netlink.FilterDel(f); e != nil && first == nil {
					first = e
				}
			}
		}
	}
	return first
}
func (m *Manager) Close() error {
	m.mu.Lock()
	cancel := m.monitorCancel
	m.monitorCancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		m.monitorWG.Wait()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var first error
	for index := range m.attached {
		if err := deleteOwnedFilters(index); err != nil && first == nil {
			first = err
		}
	}
	if m.collection != nil {
		m.collection.Close()
		m.collection = nil
	}
	m.endpoints, m.rules, m.counts, m.active = nil, nil, nil, nil
	m.attached = make(map[int]struct{})
	return first
}
