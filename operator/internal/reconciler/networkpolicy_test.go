package reconciler

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestHostAPIPort(t *testing.T) {
	cases := []struct {
		url  string
		want int32
	}{
		{"http://gladys.gladys.svc.cluster.local", 80},
		{"https://gladys.example.com", 443},
		{"http://gladys.gladys.svc.cluster.local:1443", 1443},
		{"https://gladys.example.com:8443", 8443},
		{"://broken", 80},
		{"http://gladys.example.com:notaport", 80},
	}
	for _, tc := range cases {
		if got := HostAPIPort(tc.url); got != tc.want {
			t.Errorf("HostAPIPort(%q) = %d, want %d", tc.url, got, tc.want)
		}
	}
}

func TestParseNetworkPolicyEnabled(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", true},
		{"true", true},
		{"TRUE", true},
		{"1", true},
		{"false", false},
		{" False ", false},
		{"FALSE", false},
	}
	for _, tc := range cases {
		if got := ParseNetworkPolicyEnabled(tc.raw); got != tc.want {
			t.Errorf("ParseNetworkPolicyEnabled(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestParseCIDRs(t *testing.T) {
	got := ParseCIDRs(" 10.0.0.0/8 , ,172.16.0.0/12,")
	if len(got) != 2 || got[0] != "10.0.0.0/8" || got[1] != "172.16.0.0/12" {
		t.Fatalf("ParseCIDRs = %v", got)
	}
	if empty := ParseCIDRs("  , "); len(empty) != 0 {
		t.Fatalf("ParseCIDRs empty = %v", empty)
	}
}

func TestBuildNetworkPolicies(t *testing.T) {
	cr := testIntegration()
	cr.Spec.HostAPIURL = "http://gladys.gladys.svc.cluster.local:1443"
	policies := BuildNetworkPolicies(cr, Config{
		ClusterPodCIDRs:     []string{"10.244.0.0/16", "fd00:10:244::/64"},
		ClusterServiceCIDRs: []string{"10.96.0.0/12", "fd00:10:96::/112"},
	})
	if len(policies) != 2 {
		t.Fatalf("policies = %d, want 2", len(policies))
	}

	hash := IntegrationHash(cr.Spec.Selector)
	integration := policies[0]
	hostAPI := policies[1]
	if integration.Name != "gladys-integration-"+hash {
		t.Errorf("integration policy name = %q", integration.Name)
	}
	if hostAPI.Name != "gladys-integration-"+hash+"-host-api" {
		t.Errorf("host API policy name = %q", hostAPI.Name)
	}
	for _, policy := range policies {
		if policy.Namespace != cr.Namespace {
			t.Errorf("policy namespace = %q", policy.Namespace)
		}
		if policy.Labels[ManagedByLabel] != ManagedByValue || policy.Labels[IntegrationHashLabel] != hash {
			t.Errorf("policy labels = %v", policy.Labels)
		}
		if _, ok := policy.Labels[IntegrationLabel]; ok {
			t.Errorf("NetworkPolicy must not carry the long integration label")
		}
		if len(policy.OwnerReferences) != 1 || policy.OwnerReferences[0].Name != cr.Name {
			t.Errorf("policy ownerRefs = %v", policy.OwnerReferences)
		}
	}

	if integration.Spec.PodSelector.MatchLabels[IntegrationHashLabel] != hash {
		t.Errorf("integration podSelector = %v", integration.Spec.PodSelector)
	}
	if len(integration.Spec.PolicyTypes) != 2 ||
		integration.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress ||
		integration.Spec.PolicyTypes[1] != networkingv1.PolicyTypeEgress {
		t.Errorf("integration policyTypes = %v", integration.Spec.PolicyTypes)
	}
	if len(integration.Spec.Ingress) != 0 {
		t.Errorf("integration ingress = %v, want empty deny", integration.Spec.Ingress)
	}
	if len(integration.Spec.Egress) != 4 {
		t.Fatalf("integration egress rules = %d, want 4", len(integration.Spec.Egress))
	}

	dnsRule := integration.Spec.Egress[0]
	if len(dnsRule.To) != 1 || dnsRule.To[0].NamespaceSelector == nil ||
		dnsRule.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
		t.Errorf("DNS rule = %+v", dnsRule)
	}
	if len(dnsRule.Ports) != 2 ||
		*dnsRule.Ports[0].Protocol != corev1.ProtocolUDP || dnsRule.Ports[0].Port.IntVal != 53 ||
		*dnsRule.Ports[1].Protocol != corev1.ProtocolTCP || dnsRule.Ports[1].Port.IntVal != 53 {
		t.Errorf("DNS ports = %+v", dnsRule.Ports)
	}

	gladysRule := integration.Spec.Egress[1]
	if len(gladysRule.To) != 1 || gladysRule.To[0].PodSelector == nil ||
		gladysRule.To[0].PodSelector.MatchLabels["app.kubernetes.io/name"] != "gladys" {
		t.Errorf("Gladys rule = %+v", gladysRule)
	}
	if len(gladysRule.Ports) != 1 || *gladysRule.Ports[0].Protocol != corev1.ProtocolTCP ||
		gladysRule.Ports[0].Port.IntVal != 1443 {
		t.Errorf("Gladys ports = %+v", gladysRule.Ports)
	}

	ipv4Rule := integration.Spec.Egress[2]
	if len(ipv4Rule.To) != 1 || ipv4Rule.To[0].IPBlock == nil ||
		ipv4Rule.To[0].IPBlock.CIDR != "0.0.0.0/0" {
		t.Errorf("IPv4 rule = %+v", ipv4Rule)
	}
	if got := ipv4Rule.To[0].IPBlock.Except; len(got) != 2 || got[0] != "10.244.0.0/16" || got[1] != "10.96.0.0/12" {
		t.Errorf("IPv4 except = %v", got)
	}

	ipv6Rule := integration.Spec.Egress[3]
	if len(ipv6Rule.To) != 1 || ipv6Rule.To[0].IPBlock == nil ||
		ipv6Rule.To[0].IPBlock.CIDR != "::/0" {
		t.Errorf("IPv6 rule = %+v", ipv6Rule)
	}
	if got := ipv6Rule.To[0].IPBlock.Except; len(got) != 2 || got[0] != "fd00:10:244::/64" || got[1] != "fd00:10:96::/112" {
		t.Errorf("IPv6 except = %v", got)
	}

	if hostAPI.Spec.PodSelector.MatchLabels["app.kubernetes.io/name"] != "gladys" {
		t.Errorf("host API selector = %v", hostAPI.Spec.PodSelector)
	}
	if len(hostAPI.Spec.PolicyTypes) != 1 || hostAPI.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress {
		t.Errorf("host API policyTypes = %v", hostAPI.Spec.PolicyTypes)
	}
	if len(hostAPI.Spec.Ingress) != 1 {
		t.Fatalf("host API ingress rules = %d", len(hostAPI.Spec.Ingress))
	}
	fromRule := hostAPI.Spec.Ingress[0]
	if len(fromRule.From) != 1 || fromRule.From[0].PodSelector == nil ||
		fromRule.From[0].PodSelector.MatchLabels[IntegrationHashLabel] != hash {
		t.Errorf("host API from = %+v", fromRule.From)
	}
	if len(fromRule.Ports) != 1 || *fromRule.Ports[0].Protocol != corev1.ProtocolTCP ||
		fromRule.Ports[0].Port.IntVal != 1443 {
		t.Errorf("host API ports = %+v", fromRule.Ports)
	}
}

func TestBuildNetworkPoliciesWithoutIPv6AndDefaults(t *testing.T) {
	cr := testIntegration()
	cr.Spec.HostAPIURL = "https://gladys.example.com"
	cr.Spec.Selector = "Ext Demo"
	policies := BuildNetworkPolicies(cr, Config{})
	integration := policies[0]
	if len(integration.Spec.Egress) != 3 {
		t.Fatalf("egress rules = %d, want 3 without IPv6 CIDRs", len(integration.Spec.Egress))
	}
	if integration.Spec.PodSelector.MatchLabels[IntegrationHashLabel] != IntegrationHash("Ext Demo") {
		t.Errorf("podSelector must rely on integration-hash")
	}
	if port := integration.Spec.Egress[1].Ports[0].Port.IntVal; port != 443 {
		t.Errorf("https Gladys port = %d, want 443", port)
	}
	ipBlock := integration.Spec.Egress[2].To[0].IPBlock
	if ipBlock.CIDR != "0.0.0.0/0" || len(ipBlock.Except) != 0 {
		t.Errorf("ipBlock = %+v", ipBlock)
	}
}
