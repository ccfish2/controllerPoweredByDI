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

// Compile currently implements default-deny ingress and an explicit allow-all
// ingress rule. Other ingress allow rules and egress isolation fail closed.
func Compile(config sharednp.NodePolicyConfig) (string, error) {
	var deniedIPs, allowAllIPs []string
	for _, policy := range config.Policies {
		types := policy.PolicyTypes
		ingressIsolated := len(types) == 0 // Kubernetes defaults omitted policyTypes to Ingress.
		for _, policyType := range types {
			if string(policyType) == "Egress" {
				return "", fmt.Errorf("egress NetworkPolicy compilation is not implemented (%s/%s)", policy.Namespace, policy.Name)
			}
			if string(policyType) == "Ingress" {
				ingressIsolated = true
			}
		}
		if !ingressIsolated {
			continue
		}
		podIPs := selectedPodIPs(policy.SelectedPods)
		if len(policy.Ingress) > 0 {
			if !hasAllowAllIngress(policy.Ingress) {
				return "", fmt.Errorf("ingress allow-rule compilation is not implemented (%s/%s)", policy.Namespace, policy.Name)
			}
			allowAllIPs = append(allowAllIPs, podIPs...)
			continue
		}
		deniedIPs = append(deniedIPs, podIPs...)
	}
	sort.Strings(allowAllIPs)
	allowAllIPs = unique(allowAllIPs)
	allowed := make(map[string]struct{}, len(allowAllIPs))
	for _, ip := range allowAllIPs {
		allowed[ip] = struct{}{}
	}
	sort.Strings(deniedIPs)
	deniedIPs = unique(deniedIPs)
	var ips []string
	for _, ip := range deniedIPs {
		if _, ok := allowed[ip]; !ok {
			ips = append(ips, ip)
		}
	}
	var b strings.Builder
	b.WriteString("flush chain inet " + TableName + " forward\n")
	if len(ips) == 0 {
		return b.String(), nil
	}
	b.WriteString("add rule inet " + TableName + " forward ct state established,related accept\n")
	for _, ip := range ips {
		if strings.Contains(ip, ":") {
			b.WriteString(fmt.Sprintf("add rule inet %s forward ip6 daddr %s drop\n", TableName, ip))
		} else {
			b.WriteString(fmt.Sprintf("add rule inet %s forward ip daddr %s drop\n", TableName, ip))
		}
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

func hasAllowAllIngress(rules []networkingv1.NetworkPolicyIngressRule) bool {
	for _, rule := range rules {
		if len(rule.From) == 0 && len(rule.Ports) == 0 {
			return true
		}
	}
	return false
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
