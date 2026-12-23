package reconciler

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
)

const (
	GladysAppLabelName  = "app.kubernetes.io/name"
	GladysAppLabelValue = "gladys"
	DnsNamespaceLabel   = "kubernetes.io/metadata.name"
	DnsNamespaceValue   = "kube-system"
)

func ParseNetworkPolicyEnabled(raw string) bool {
	return !strings.EqualFold(strings.TrimSpace(raw), "false")
}

func ParseCIDRs(raw string) []string {
	var cidrs []string
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			cidrs = append(cidrs, trimmed)
		}
	}
	return cidrs
}

func HostAPIPort(rawURL string) int32 {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return 80
	}
	if port := parsed.Port(); port != "" {
		if number, err := strconv.Atoi(port); err == nil && number > 0 && number <= 65535 {
			return int32(number)
		}
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return 443
	}
	return 80
}

func NetworkPolicyNames(selector string) (string, string) {
	hash := IntegrationHash(selector)
	return fmt.Sprintf("gladys-integration-%s", hash), fmt.Sprintf("gladys-integration-%s-host-api", hash)
}

func BuildNetworkPolicies(cr *gladysv1alpha1.GladysIntegration, cfg Config) []networkingv1.NetworkPolicy {
	hash := IntegrationHash(cr.Spec.Selector)
	integrationName, hostAPIName := NetworkPolicyNames(cr.Spec.Selector)
	port := HostAPIPort(cr.Spec.HostAPIURL)
	labels := map[string]string{
		ManagedByLabel:       ManagedByValue,
		IntegrationHashLabel: hash,
	}
	ownerRefs := []metav1.OwnerReference{OwnerReference(cr)}

	var ipv4Except, ipv6Except []string
	for _, cidr := range append(append([]string{}, cfg.ClusterPodCIDRs...), cfg.ClusterServiceCIDRs...) {
		if strings.TrimSpace(cidr) == "" {
			continue
		}
		if strings.Contains(cidr, ":") {
			ipv6Except = append(ipv6Except, cidr)
		} else {
			ipv4Except = append(ipv4Except, cidr)
		}
	}

	egress := []networkingv1.NetworkPolicyEgressRule{
		{
			To: []networkingv1.NetworkPolicyPeer{
				{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{DnsNamespaceLabel: DnsNamespaceValue},
					},
				},
			},
			Ports: []networkingv1.NetworkPolicyPort{
				tcpUDPPort(corev1.ProtocolUDP, 53),
				tcpUDPPort(corev1.ProtocolTCP, 53),
			},
		},
		{
			To: []networkingv1.NetworkPolicyPeer{
				{
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{GladysAppLabelName: GladysAppLabelValue},
					},
				},
			},
			Ports: []networkingv1.NetworkPolicyPort{tcpUDPPort(corev1.ProtocolTCP, port)},
		},
		{
			To: []networkingv1.NetworkPolicyPeer{
				{
					IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: ipv4Except},
				},
			},
		},
	}
	if len(ipv6Except) > 0 {
		egress = append(egress, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{
				{
					IPBlock: &networkingv1.IPBlock{CIDR: "::/0", Except: ipv6Except},
				},
			},
		})
	}

	integrationPolicy := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:            integrationName,
			Namespace:       cr.Namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs,
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{IntegrationHashLabel: hash},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{},
			Egress:      egress,
		},
	}

	hostAPIPolicy := networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:            hostAPIName,
			Namespace:       cr.Namespace,
			Labels:          labels,
			OwnerReferences: ownerRefs,
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{GladysAppLabelName: GladysAppLabelValue},
			},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From: []networkingv1.NetworkPolicyPeer{
						{
							PodSelector: &metav1.LabelSelector{
								MatchLabels: map[string]string{IntegrationHashLabel: hash},
							},
						},
					},
					Ports: []networkingv1.NetworkPolicyPort{tcpUDPPort(corev1.ProtocolTCP, port)},
				},
			},
		},
	}

	return []networkingv1.NetworkPolicy{integrationPolicy, hostAPIPolicy}
}

func tcpUDPPort(protocol corev1.Protocol, port int32) networkingv1.NetworkPolicyPort {
	value := intstr.FromInt32(port)
	return networkingv1.NetworkPolicyPort{
		Protocol: &protocol,
		Port:     &value,
	}
}
