package nftables

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os/exec"
	"sort"
	"strings"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	networkingv1 "k8s.io/api/networking/v1"
)

const TableName = "dolphin_np"

type CommandRunner interface {
	Run(context.Context, string, []byte) error
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, binary string, input []byte) error {
	cmd := exec.CommandContext(ctx, binary, "-f", "-")
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s -f -: %w: %s", binary, err, strings.TrimSpace(string(output)))
	}
	return nil
}

type Manager struct {
	Binary string
	Runner CommandRunner
	DryRun bool
}

func NewManager(binary string, runner CommandRunner, dryRun bool) *Manager {
	if binary == "" {
		binary = "nft"
	}
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Manager{Binary: binary, Runner: runner, DryRun: dryRun}
}

func (m *Manager) Apply(ctx context.Context, config sharednp.NodePolicyConfig) error {
	script, err := Compile(config)
	if err != nil {
		return err
	}
	if m.DryRun {
		return nil
	}
	// Create the owned table once. The following flush/rebuild is one nftables
	// transaction, so packets never observe a partially installed ruleset.
	list := exec.CommandContext(ctx, m.Binary, "list", "table", "inet", TableName)
	if err := list.Run(); err != nil {
		if err := m.Runner.Run(ctx, m.Binary, []byte("add table inet "+TableName+"\n")); err != nil {
			return fmt.Errorf("create owned nftables table: %w", err)
		}
	}
	chain := exec.CommandContext(ctx, m.Binary, "list", "chain", "inet", TableName, "forward")
	if err := chain.Run(); err != nil {
		createChain := "add chain inet " + TableName + " forward { type filter hook forward priority -10; policy accept; }\n"
		if err := m.Runner.Run(ctx, m.Binary, []byte(createChain)); err != nil {
			return fmt.Errorf("create owned nftables forward chain: %w", err)
		}
	}
	if err := m.Runner.Run(ctx, m.Binary, []byte(script)); err != nil {
		return fmt.Errorf("apply nftables snapshot %s: %w", config.Revision, err)
	}
	return nil
}

// Compile creates an additive allow phase followed by destination-scoped drops.
// Every policy selecting a destination contributes to the same allow set, which
// preserves Kubernetes NetworkPolicy's additive semantics.
func Compile(config sharednp.NodePolicyConfig) (string, error) {
	type allow struct {
		src, dst string
		port     sharednp.CompiledPort
	}
	var isolated []string
	var allows []allow
	allowAllDestinations := map[string]struct{}{}
	for _, policy := range config.Policies {
		ingressIsolated := len(policy.PolicyTypes) == 0
		for _, pt := range policy.PolicyTypes {
			switch pt {
			case networkingv1.PolicyTypeIngress:
				ingressIsolated = true
			case networkingv1.PolicyTypeEgress:
				return "", fmt.Errorf("egress NetworkPolicy compilation is not implemented (%s/%s)", policy.Namespace, policy.Name)
			default:
				return "", fmt.Errorf("unsupported policy type %q (%s/%s)", pt, policy.Namespace, policy.Name)
			}
		}
		if !ingressIsolated {
			continue
		}
		if len(policy.Ingress) > 0 && len(policy.CompiledIngress) == 0 {
			return "", fmt.Errorf("policy %s/%s contains uncompiled ingress rules; controller snapshot is incompatible", policy.Namespace, policy.Name)
		}
		dsts := selectedPodIPs(policy.SelectedPods)
		isolated = append(isolated, dsts...)
		for _, rule := range policy.CompiledIngress {
			if rule.FromAll && len(rule.Ports) == 0 {
				for _, dst := range dsts {
					allowAllDestinations[dst] = struct{}{}
				}
			}
			srcs := rule.FromIPs
			if rule.FromAll {
				srcs = []string{"0.0.0.0/0", "::/0"}
			} else if len(srcs) == 0 {
				continue // selector peer currently resolves to no source pods.
			}
			ports := rule.Ports
			if len(ports) == 0 {
				ports = []sharednp.CompiledPort{{Protocol: "all"}}
			}
			for _, dst := range dsts {
				for _, src := range srcs {
					for _, port := range ports {
						if net.ParseIP(src) == nil {
							if _, _, err := net.ParseCIDR(src); err != nil {
								return "", fmt.Errorf("invalid compiled source %q in %s/%s", src, policy.Namespace, policy.Name)
							}
						}
						if port.Protocol != "all" && port.Protocol != "TCP" && port.Protocol != "UDP" {
							return "", fmt.Errorf("unsupported compiled protocol %q (%s/%s)", port.Protocol, policy.Namespace, policy.Name)
						}
						if port.Protocol != "all" && (port.Port < 1 || port.Port > 65535 || (port.EndPort != 0 && (port.EndPort < port.Port || port.EndPort > 65535))) {
							return "", fmt.Errorf("invalid compiled port range (%s/%s)", policy.Namespace, policy.Name)
						}
						allows = append(allows, allow{src: src, dst: dst, port: port})
					}
				}
			}
		}
	}
	sort.Strings(isolated)
	isolated = unique(isolated)
	filtered := isolated[:0]
	for _, dst := range isolated {
		if _, ok := allowAllDestinations[dst]; !ok {
			filtered = append(filtered, dst)
		}
	}
	isolated = filtered
	sort.Slice(allows, func(i, j int) bool {
		a, b := allows[i], allows[j]
		return fmt.Sprintf("%s|%s|%s|%05d|%05d", a.dst, a.src, a.port.Protocol, a.port.Port, a.port.EndPort) <
			fmt.Sprintf("%s|%s|%s|%05d|%05d", b.dst, b.src, b.port.Protocol, b.port.Port, b.port.EndPort)
	})
	var b strings.Builder
	b.WriteString("flush chain inet " + TableName + " forward\n")
	if len(isolated) == 0 {
		return b.String(), nil
	}
	b.WriteString("add rule inet " + TableName + " forward ct state established,related accept\n")
	seen := map[string]bool{}
	for _, a := range allows {
		if _, unrestricted := allowAllDestinations[a.dst]; unrestricted {
			continue
		}
		if strings.Contains(a.src, ":") != strings.Contains(a.dst, ":") {
			continue
		}
		family, addrExpr := "ip", "ip saddr "
		if strings.Contains(a.dst, ":") {
			family = "ip6"
		}
		if strings.Contains(a.src, ":") {
			addrExpr = "ip6 saddr "
		} else if strings.Contains(a.src, "/") && strings.Contains(a.src, ":") {
			addrExpr = "ip6 saddr "
		}
		match := addrExpr + a.src + " " + family + " daddr " + a.dst
		if a.port.Protocol == "TCP" || a.port.Protocol == "UDP" {
			proto := strings.ToLower(a.port.Protocol)
			match += " " + proto + " dport " + fmt.Sprint(a.port.Port)
			if a.port.EndPort != 0 && a.port.EndPort != a.port.Port {
				match += "-" + fmt.Sprint(a.port.EndPort)
			}
		}
		line := "add rule inet " + TableName + " forward " + match + " accept\n"
		if !seen[line] {
			b.WriteString(line)
			seen[line] = true
		}
	}
	for _, ip := range isolated {
		family, expr := "ip", "ip daddr "
		if strings.Contains(ip, ":") {
			family = "ip6"
			expr = "ip6 daddr "
		}
		_ = family
		b.WriteString("add rule inet " + TableName + " forward " + expr + ip + " drop\n")
	}
	return b.String(), nil
}

func selectedPodIPs(pods []sharednp.PodReference) []string {
	var ips []string
	for _, pod := range pods {
		for _, rawIP := range append([]string{pod.PodIP}, pod.PodIPs...) {
			if parsed := net.ParseIP(rawIP); parsed != nil {
				ips = append(ips, parsed.String())
			}
		}
	}
	return ips
}

func unique(values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}
