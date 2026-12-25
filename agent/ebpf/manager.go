// Package ebpf implements CO-RE TC loading and per-veth attachment. The current
// object is pass-through only; non-empty policy snapshots are never acknowledged.
package ebpf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/rlimit"
	"github.com/vishvananda/netlink"
)

const (
	defaultObjectPath = "/usr/lib/dolphin/dolphin_bpfel.o"
	defaultPinPath    = "/sys/fs/bpf/dolphin"
	filterPriority    = 49152
	passVerdict       = uint32(0) // TC_ACT_OK
)

var ErrPolicyTranslationNotImplemented = errors.New("eBPF policy translation is not implemented; refusing to acknowledge a non-empty policy snapshot")

type Manager struct {
	ObjectPath string
	PinPath    string
	mu         sync.Mutex
	collection *ebpf.Collection
	policyMap  *ebpf.Map
	attached   map[int]struct{}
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

// Apply loads the CO-RE object and attaches pass-through ingress/egress programs
// to host-side workload veth interfaces. It returns an explicit error for
// non-empty snapshots because this initial object does not yet enforce policy.
func (m *Manager) Apply(ctx context.Context, config sharednp.NodePolicyConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return err
	}
	links, err := podVethLinks()
	if err != nil {
		return err
	}
	current := make(map[int]struct{}, len(links))
	for _, link := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		index := link.Attrs().Index
		current[index] = struct{}{}
		if _, ok := m.attached[index]; !ok {
			if err := attachPair(link, m.collection.Programs["dolphin_ingress"], m.collection.Programs["dolphin_egress"]); err != nil {
				return fmt.Errorf("attach TC programs to %s (ifindex %d): %w", link.Attrs().Name, index, err)
			}
			m.attached[index] = struct{}{}
		}
		if err := m.policyMap.Update(uint32(index), passVerdict, ebpf.UpdateAny); err != nil {
			return fmt.Errorf("initialize verdict for ifindex %d: %w", index, err)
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
		_ = m.policyMap.Delete(uint32(index))
		_ = deleteOwnedFilters(index)
		delete(m.attached, index)
	}
	// Pinned maps survive process restarts. Remove entries for interfaces that
	// no longer exist, including entries left by a previous Node Agent process.
	var key, value uint32
	iterator := m.policyMap.Iterate()
	for iterator.Next(&key, &value) {
		if _, ok := current[int(key)]; !ok {
			if err := m.policyMap.Delete(key); err != nil {
				return fmt.Errorf("remove stale interface map key %d: %w", key, err)
			}
		}
	}
	if err := iterator.Err(); err != nil {
		return fmt.Errorf("iterate interface policy map: %w", err)
	}
	if err := validatePolicySnapshot(config); err != nil {
		return err
	}
	return nil
}

func validatePolicySnapshot(config sharednp.NodePolicyConfig) error {
	if len(config.Policies) != 0 {
		return ErrPolicyTranslationNotImplemented
	}
	return nil
}

func (m *Manager) load() error {
	if m.collection != nil {
		return nil
	}
	if _, err := os.Stat(m.ObjectPath); err != nil {
		return fmt.Errorf("CO-RE eBPF object %q unavailable: %w", m.ObjectPath, err)
	}
	spec, err := ebpf.LoadCollectionSpec(m.ObjectPath)
	if err != nil {
		return fmt.Errorf("read CO-RE object: %w", err)
	}
	if spec.Programs["dolphin_ingress"] == nil || spec.Programs["dolphin_egress"] == nil || spec.Maps["if_policy"] == nil {
		return errors.New("CO-RE object is missing expected programs or if_policy map")
	}
	if err := os.MkdirAll(m.PinPath, 0700); err != nil {
		return fmt.Errorf("create BPF pin directory: %w", err)
	}
	replacements := make(map[string]*ebpf.Map)
	for name := range spec.Maps {
		pinned := m.PinPath + "/" + name
		if _, statErr := os.Stat(pinned); statErr == nil {
			existing, loadErr := ebpf.LoadPinnedMap(pinned, nil)
			if loadErr != nil {
				return fmt.Errorf("open pinned BPF map %s: %w", pinned, loadErr)
			}
			replacements[name] = existing
		}
	}

	if err := rlimit.RemoveMemlock(); err != nil {
		return fmt.Errorf("remove memlock limit: %w", err)
	}

	collection, err := ebpf.NewCollectionWithOptions(spec, ebpf.CollectionOptions{
		Maps: ebpf.MapOptions{PinPath: m.PinPath}, MapReplacements: replacements,
	})
	if err != nil {
		for _, existing := range replacements {
			existing.Close()
		}
		return fmt.Errorf("load CO-RE collection (check BPF capabilities, BTF and bpffs): %w", err)
	}
	for _, existing := range replacements {
		existing.Close()
	}
	m.collection, m.policyMap = collection, collection.Maps["if_policy"]
	return nil
}

func podVethLinks() ([]netlink.Link, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, fmt.Errorf("list host links: %w", err)
	}
	out := make([]netlink.Link, 0)
	for _, link := range links {
		attrs := link.Attrs()
		// Host-side veth discovery is CNI-independent. Veths are the host peers
		// of workload namespace interfaces for bridge and routed CNI layouts.
		if attrs != nil && link.Type() == "veth" {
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
				if delErr := netlink.FilterDel(item); delErr != nil {
					return fmt.Errorf("replace owned TC filter: %w", delErr)
				}
			}
		}
		if retryErr := netlink.FilterAdd(filter); retryErr != nil {
			return fmt.Errorf("attach %s TC filter: %w", name, retryErr)
		}
	}
	return nil
}

func deleteOwnedFilters(ifindex int) error {
	link, err := netlink.LinkByIndex(ifindex)
	if err != nil {
		return nil
	}
	var first error
	for _, parent := range []uint32{netlink.HANDLE_MIN_INGRESS, netlink.HANDLE_MIN_EGRESS} {
		filters, listErr := netlink.FilterList(link, parent)
		if listErr != nil {
			if first == nil {
				first = listErr
			}
			continue
		}
		for _, filter := range filters {
			bpf, ok := filter.(*netlink.BpfFilter)
			if ok && (bpf.Name == "dolphin_in" || bpf.Name == "dolphin_out") {
				if err := netlink.FilterDel(filter); err != nil && first == nil {
					first = err
				}
			}
		}
	}
	return first
}

// Close detaches this manager's filters and releases loaded program references.
func (m *Manager) Close() error {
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
		m.policyMap = nil
	}
	m.attached = make(map[int]struct{})
	return first
}
