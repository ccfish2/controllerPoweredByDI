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
	for _, name := range []string{"admin", "standard", "baseline"} {
		check := exec.CommandContext(ctx, m.Binary, "list", "chain", "inet", TableName, name)
		if err := check.Run(); err != nil {
			if err := m.Runner.Run(ctx, m.Binary, []byte("add chain inet "+TableName+" "+name+"\n")); err != nil {
				return fmt.Errorf("create owned nftables %s chain: %w", name, err)
			}
		}
	}
	if err := m.Runner.Run(ctx, m.Binary, []byte(script)); err != nil {
		return fmt.Errorf("apply nftables snapshot %s: %w", config.Revision, err)
	}
	return nil
}

// Compile emits a tiered ruleset. The forward base chain evaluates Admin first,
// then standard Kubernetes NetworkPolicy, then Baseline. A Pass action returns
// from the current CNP tier chain and therefore skips the remaining policies in
// that tier while continuing with the next tier.
func Compile(config sharednp.NodePolicyConfig) (string, error) {
	type ruleLine struct {
		priority   int32
		policyName string
		index      int
		line       string
	}
	var adminRules, baselineRules []ruleLine
	var isolated []string
	var standardAllows []string
	allowAllDestinations := map[string]bool{}

	policies := append([]sharednp.Policy(nil), config.Policies...)
	sort.Slice(policies, func(i, j int) bool {
		if policies[i].Priority != policies[j].Priority {
			return policies[i].Priority < policies[j].Priority
		}
		if policies[i].Namespace != policies[j].Namespace {
			return policies[i].Namespace < policies[j].Namespace
		}
		return policies[i].Name < policies[j].Name
	})
	for _, policy := range policies {
		dsts := selectedPodIPs(policy.SelectedPods)
		switch policy.Source {
		case "Admin", "Baseline":
			target := &adminRules
			if policy.Source == "Baseline" {
				target = &baselineRules
			}
			appendTierRules := func(direction string, rules []sharednp.CompiledAdminRule) error {
				for _, rule := range rules {
					if rule.Action != "Accept" && rule.Action != "Deny" && rule.Action != "Pass" {
						return fmt.Errorf("unsupported ClusterNetworkPolicy action %q (%s)", rule.Action, policy.Name)
					}
					peers := rule.Peers
					if rule.AllPeers {
						peers = []string{"0.0.0.0/0", "::/0"}
					}
					if len(peers) == 0 {
						continue
					}
					for _, selected := range dsts {
						for _, peer := range peers {
							if net.ParseIP(peer) == nil {
								if _, _, err := net.ParseCIDR(peer); err != nil {
									return fmt.Errorf("invalid compiled peer %q in ClusterNetworkPolicy %s", peer, policy.Name)
								}
							}
							src, dst := peer, selected
							if direction == "egress" {
								src, dst = selected, peer
							}
							if strings.Contains(src, ":") != strings.Contains(dst, ":") {
								continue
							}
							addr := "ip saddr " + src + " ip daddr " + dst
							if strings.Contains(src, ":") {
								addr = "ip6 saddr " + src + " ip6 daddr " + dst
							}
							ports := append([]sharednp.CompiledPort(nil), rule.Ports...)
							if direction == "egress" && rule.HasNamedPorts {
								ports = append(ports, rule.PeerPorts[peer]...)
								if len(ports) == 0 {
									continue
								} // The peer pod does not expose this named port.
							}
							if len(ports) == 0 {
								ports = []sharednp.CompiledPort{{Protocol: "all"}}
							}
							for _, port := range ports {
								match := addr
								if port.Protocol == "TCP" || port.Protocol == "UDP" {
									proto := strings.ToLower(port.Protocol)
									if port.Port < 1 || port.Port > 65535 {
										return fmt.Errorf("invalid destination port in ClusterNetworkPolicy %s", policy.Name)
									}
									match += " " + proto + " dport " + fmt.Sprint(port.Port)
									if port.EndPort != 0 && port.EndPort != port.Port {
										match += "-" + fmt.Sprint(port.EndPort)
									}
								} else if port.Protocol != "all" {
									return fmt.Errorf("unsupported protocol %q in ClusterNetworkPolicy %s", port.Protocol, policy.Name)
								}
								verdict := "accept"
								if rule.Action == "Deny" {
									verdict = "drop"
								}
								if rule.Action == "Pass" {
									verdict = "return"
								}
								*target = append(*target, ruleLine{priority: policy.Priority, policyName: policy.Name, index: rule.RuleIndex, line: "add rule inet " + TableName + " " + map[bool]string{true: "admin", false: "baseline"}[policy.Source == "Admin"] + " " + match + " " + verdict + "\n"})
							}
						}
					}
				}
				return nil
			}
			if err := appendTierRules("ingress", policy.AdminIngress); err != nil {
				return "", err
			}
			if err := appendTierRules("egress", policy.AdminEgress); err != nil {
				return "", err
			}
		case "", "KubernetesNetworkPolicy":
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
			isolated = append(isolated, dsts...)
			for _, rule := range policy.CompiledIngress {
				if rule.FromAll && len(rule.Ports) == 0 {
					for _, dst := range dsts {
						allowAllDestinations[dst] = true
						expr := "ip daddr "
						if strings.Contains(dst, ":") {
							expr = "ip6 daddr "
						}
						standardAllows = append(standardAllows, "add rule inet "+TableName+" standard "+expr+dst+" accept\n")
					}
				}
				srcs := rule.FromIPs
				if rule.FromAll {
					srcs = []string{"0.0.0.0/0", "::/0"}
				} else if len(srcs) == 0 {
					continue
				}
				ports := rule.Ports
				if len(ports) == 0 {
					ports = []sharednp.CompiledPort{{Protocol: "all"}}
				}
				for _, dst := range dsts {
					for _, src := range srcs {
						if net.ParseIP(src) == nil {
							if _, _, err := net.ParseCIDR(src); err != nil {
								return "", fmt.Errorf("invalid compiled source %q in %s/%s", src, policy.Namespace, policy.Name)
							}
						}
						if strings.Contains(src, ":") != strings.Contains(dst, ":") {
							continue
						}
						family, srcExpr, dstExpr := "ip", "ip saddr ", "ip daddr "
						if strings.Contains(dst, ":") {
							family, srcExpr, dstExpr = "ip6", "ip6 saddr ", "ip6 daddr "
						}
						_ = family
						for _, port := range ports {
							match := srcExpr + src + " " + dstExpr + dst
							if port.Protocol == "TCP" || port.Protocol == "UDP" {
								proto := strings.ToLower(port.Protocol)
								match += " " + proto + " dport " + fmt.Sprint(port.Port)
								if port.EndPort != 0 && port.EndPort != port.Port {
									match += "-" + fmt.Sprint(port.EndPort)
								}
							} else if port.Protocol != "all" {
								return "", fmt.Errorf("unsupported compiled protocol %q (%s/%s)", port.Protocol, policy.Namespace, policy.Name)
							}
							standardAllows = append(standardAllows, "add rule inet "+TableName+" standard "+match+" accept\n")
						}
					}
				}
			}
		default:
			return "", fmt.Errorf("unknown policy source %q (%s)", policy.Source, policy.Name)
		}
	}
	sort.Slice(adminRules, func(i, j int) bool {
		if adminRules[i].priority != adminRules[j].priority {
			return adminRules[i].priority < adminRules[j].priority
		}
		if adminRules[i].policyName != adminRules[j].policyName {
			return adminRules[i].policyName < adminRules[j].policyName
		}
		if adminRules[i].index != adminRules[j].index {
			return adminRules[i].index < adminRules[j].index
		}
		return adminRules[i].line < adminRules[j].line
	})
	sort.Slice(baselineRules, func(i, j int) bool {
		if baselineRules[i].priority != baselineRules[j].priority {
			return baselineRules[i].priority < baselineRules[j].priority
		}
		if baselineRules[i].policyName != baselineRules[j].policyName {
			return baselineRules[i].policyName < baselineRules[j].policyName
		}
		if baselineRules[i].index != baselineRules[j].index {
			return baselineRules[i].index < baselineRules[j].index
		}
		return baselineRules[i].line < baselineRules[j].line
	})
	sort.Strings(isolated)
	isolated = unique(isolated)
	filtered := isolated[:0]
	for _, dst := range isolated {
		if !allowAllDestinations[dst] {
			filtered = append(filtered, dst)
		}
	}
	isolated = filtered
	sort.Strings(standardAllows)
	standardAllows = unique(standardAllows)

	var b strings.Builder
	b.WriteString("flush chain inet " + TableName + " forward\n")
	b.WriteString("flush chain inet " + TableName + " admin\n")
	b.WriteString("flush chain inet " + TableName + " standard\n")
	b.WriteString("flush chain inet " + TableName + " baseline\n")
	b.WriteString("add rule inet " + TableName + " forward jump admin\n")
	// Stateful replies and related ICMP are permitted after Admin has had
	// the opportunity to make a non-overridable Accept or Deny decision.
	b.WriteString("add rule inet " + TableName + " forward ct state established,related accept\n")
	b.WriteString("add rule inet " + TableName + " forward jump standard\n")
	b.WriteString("add rule inet " + TableName + " forward jump baseline\n")
	for _, r := range adminRules {
		b.WriteString(r.line)
	}
	for _, line := range standardAllows {
		b.WriteString(line)
	}
	for _, ip := range isolated {
		expr := "ip daddr "
		if strings.Contains(ip, ":") {
			expr = "ip6 daddr "
		}
		b.WriteString("add rule inet " + TableName + " standard " + expr + ip + " drop\n")
	}
	for _, r := range baselineRules {
		b.WriteString(r.line)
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
	sort.Strings(ips)
	return unique(ips)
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
