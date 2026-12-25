// SPDX-License-Identifier: Apache-2.0
// TC enforcement for the controller's node-specific NetworkPolicy snapshot.
#include <linux/bpf.h>
#include <linux/if_ether.h>
#include <linux/ip.h>
#include <linux/in.h>
#include <linux/ipv6.h>
#include <linux/tcp.h>
#include <linux/udp.h>
#include <linux/pkt_cls.h>
#include <bpf/bpf_helpers.h>

#define MAX_RULES_PER_ENDPOINT 256
#define DIR_INGRESS 1
#define DIR_EGRESS 2
#define TIER_ADMIN 0
#define TIER_STANDARD 1
#define TIER_BASELINE 2
#define ACTION_ALLOW 1
#define ACTION_DENY 2
#define ACTION_PASS 3
#define EP_INGRESS_ISOLATED 1

struct ip_key {
    __u32 generation;
    __u32 family; /* 4 or 6 */
    __u8 addr[16];
};
struct rule_key { struct ip_key endpoint; __u32 index; };
struct endpoint_value { __u32 flags; };
struct rule_value {
    __u8 peer[16];
    __u32 family;
    __u32 peer_prefix;
    __u32 direction;
    __u32 tier;
    __u32 priority;
    __u32 policy_order;
    __u32 rule_index;
    __u32 protocol; /* 0 any, 6 TCP, 17 UDP */
    __u32 port_start;
    __u32 port_end;
    __u32 action;
};

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(pinning, LIBBPF_PIN_BY_NAME);
    __uint(max_entries, 65536);
    __type(key, struct ip_key);
    __type(value, struct endpoint_value);
} endpoints SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(pinning, LIBBPF_PIN_BY_NAME);
    __uint(max_entries, 65536);
    __type(key, struct rule_key);
    __type(value, struct rule_value);
} rules SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(pinning, LIBBPF_PIN_BY_NAME);
    __uint(max_entries, 65536);
    __type(key, struct ip_key);
    __type(value, __u32);
} rule_counts SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_ARRAY);
    __uint(pinning, LIBBPF_PIN_BY_NAME);
    __uint(max_entries, 1);
    __type(key, __u32);
    __type(value, __u32);
} active_generation SEC(".maps");

static __always_inline int prefix_match(const __u8 *addr, const __u8 *prefix, __u32 bits)
{
    __u32 bytes = bits >> 3;
    __u32 rem = bits & 7;
    __u32 i;
    for (i = 0; i < 16; i++) {
        if (i < bytes && addr[i] != prefix[i])
            return 0;
    }
    if (rem && bytes < 16) {
        __u8 mask = (__u8)(0xff << (8 - rem));
        if ((addr[bytes] & mask) != (prefix[bytes] & mask))
            return 0;
    }
    return 1;
}

static __always_inline int rule_matches(struct rule_value *r, __u32 direction,
                                         __u8 *peer, __u32 family,
                                         __u32 protocol, __u32 port)
{
    if (r->direction != direction || r->family != family)
        return 0;
    if (!prefix_match(peer, r->peer, r->peer_prefix))
        return 0;
    if (r->protocol && r->protocol != protocol)
        return 0;
    if (r->port_start && (port < r->port_start || port > r->port_end))
        return 0;
    return 1;
}

/* Returns 1 allow, 0 drop, -1 no decision. */
static __always_inline int evaluate(__u32 direction,
                                     struct ip_key *endpoint, __u8 *peer,
                                     __u32 family, __u32 protocol, __u32 port,
                                     __u32 fragmented)
{
    __u32 zero = 0, *generation = bpf_map_lookup_elem(&active_generation, &zero);
    if (!generation)
        return -1;
    __u32 gen = *generation;
    struct ip_key epkey = *endpoint;
    epkey.generation = gen;
    struct endpoint_value *ep = bpf_map_lookup_elem(&endpoints, &epkey);
    if (!ep)
        return -1;
    /* No fragment cache is maintained; fail closed only for policy endpoints. */
    if (fragmented)
        return 0;
    __u32 *count = bpf_map_lookup_elem(&rule_counts, &epkey);
    __u32 rule_count = count ? *count : 0;

    __u32 i;
    /* Rules are indexed per endpoint, avoiding a cluster-wide scan per packet. */
    for (i = 0; i < MAX_RULES_PER_ENDPOINT && i < rule_count; i++) {
        struct rule_key key = {.endpoint = epkey, .index = i};
        struct rule_value *r = bpf_map_lookup_elem(&rules, &key);
        if (!r || r->tier != TIER_ADMIN)
            continue;
        if (!rule_matches(r, direction, peer, family, protocol, port))
            continue;
        if (r->action == ACTION_ALLOW)
            return 1;
        if (r->action == ACTION_DENY)
            return 0;
        if (r->action == ACTION_PASS)
            break;
    }

    if (direction == DIR_INGRESS && (ep->flags & EP_INGRESS_ISOLATED)) {
        for (i = 0; i < MAX_RULES_PER_ENDPOINT && i < rule_count; i++) {
            struct rule_key key = {.endpoint = epkey, .index = i};
            struct rule_value *r = bpf_map_lookup_elem(&rules, &key);
            if (!r || r->tier != TIER_STANDARD)
                continue;
            if (rule_matches(r, direction, peer, family, protocol, port) &&
                r->action == ACTION_ALLOW)
                return 1;
        }
        return 0;
    }

    for (i = 0; i < MAX_RULES_PER_ENDPOINT && i < rule_count; i++) {
        struct rule_key key = {.endpoint = epkey, .index = i};
        struct rule_value *r = bpf_map_lookup_elem(&rules, &key);
        if (!r || r->tier != TIER_BASELINE)
            continue;
        if (!rule_matches(r, direction, peer, family, protocol, port))
            continue;
        if (r->action == ACTION_ALLOW)
            return 1;
        if (r->action == ACTION_DENY)
            return 0;
        if (r->action == ACTION_PASS)
            break;
    }
    return -1;
}

static __always_inline int parse_l4(void *data, void *data_end, __u8 proto,
                                     __u32 *protocol, __u32 *port)
{
    *protocol = proto;
    *port = 0;
    if (proto == IPPROTO_TCP) {
        struct tcphdr *tcp = data;
        if ((void *)(tcp + 1) > data_end) return -1;
        *port = __builtin_bswap16(tcp->dest);
    } else if (proto == IPPROTO_UDP) {
        struct udphdr *udp = data;
        if ((void *)(udp + 1) > data_end) return -1;
        *port = __builtin_bswap16(udp->dest);
    }
    return 0;
}

static __always_inline int handle(struct __sk_buff *skb, __u32 direction)
{
    void *data = (void *)(long)skb->data;
    void *end = (void *)(long)skb->data_end;
    struct ethhdr *eth = data;
    if ((void *)(eth + 1) > end) return TC_ACT_SHOT;
    __u16 type = __builtin_bswap16(eth->h_proto);
    struct ip_key endpoint = {};
    __u8 peer[16] = {};
    __u32 family = 0, protocol = 0, port = 0, fragmented = 0;
    __u8 l4proto = 0;

    if (type == ETH_P_IP) {
        struct iphdr *ip = data + sizeof(*eth);
        if ((void *)(ip + 1) > end || ip->ihl < 5) return TC_ACT_SHOT;
        __u32 ihl = ip->ihl * 4;
        if ((void *)ip + ihl > end) return TC_ACT_SHOT;
        family = 4;
        __builtin_memcpy(endpoint.addr, direction == DIR_INGRESS ?
                         &ip->daddr : &ip->saddr, 4);
        __builtin_memcpy(peer, direction == DIR_INGRESS ?
                         &ip->saddr : &ip->daddr, 4);
        l4proto = ip->protocol;
        if ((__builtin_bswap16(ip->frag_off) & 0x1fff) != 0) {
            fragmented = 1;
            protocol = l4proto;
        } else if (parse_l4((void *)ip + ihl, end, l4proto, &protocol, &port) < 0) {
            return TC_ACT_SHOT;
        }
    } else if (type == ETH_P_IPV6) {
        struct ipv6hdr *ip6 = data + sizeof(*eth);
        if ((void *)(ip6 + 1) > end) return TC_ACT_SHOT;
        family = 6;
        __builtin_memcpy(endpoint.addr, direction == DIR_INGRESS ?
                         &ip6->daddr : &ip6->saddr, 16);
        __builtin_memcpy(peer, direction == DIR_INGRESS ?
                         &ip6->saddr : &ip6->daddr, 16);
        l4proto = ip6->nexthdr;
        void *l4 = (void *)(ip6 + 1);
        /* Walk a bounded number of IPv6 extension headers to locate TCP/UDP.
         * A packet with an unusually deep chain is denied rather than allowed
         * to bypass a port-specific policy. */
#pragma unroll
        for (int ext = 0; ext < 6; ext++) {
            if (l4proto == IPPROTO_HOPOPTS || l4proto == IPPROTO_ROUTING ||
                l4proto == IPPROTO_DSTOPTS) {
                struct ipv6_opt_hdr *opt = l4;
                if ((void *)(opt + 1) > end) return TC_ACT_SHOT;
                __u32 len = ((__u32)opt->hdrlen + 1) * 8;
                if (l4 + len > end) return TC_ACT_SHOT;
                l4proto = opt->nexthdr;
                l4 += len;
            } else if (l4proto == IPPROTO_FRAGMENT) {
                struct dolphin_frag_hdr { __u8 nexthdr; __u8 reserved; __be16 frag_off; __be32 identification; } *frag = l4;
                if ((void *)(frag + 1) > end) return TC_ACT_SHOT;
                if ((__builtin_bswap16(frag->frag_off) & 0xfff8) != 0)
                    fragmented = 1;
                l4proto = frag->nexthdr;
                l4 += sizeof(*frag);
                if (fragmented)
                    break;
            } else if (l4proto == IPPROTO_AH) {
                struct ip_auth_hdr *ah = l4;
                if ((void *)(ah + 1) > end) return TC_ACT_SHOT;
                __u32 len = ((__u32)ah->hdrlen + 2) * 4;
                if (l4 + len > end) return TC_ACT_SHOT;
                l4proto = ah->nexthdr;
                l4 += len;
            } else {
                break;
            }
        }
        if (l4proto == IPPROTO_HOPOPTS || l4proto == IPPROTO_ROUTING ||
            l4proto == IPPROTO_DSTOPTS || l4proto == IPPROTO_FRAGMENT ||
            l4proto == IPPROTO_AH) {
            fragmented = 1; /* Deep extension chain: selected endpoints fail closed. */
            protocol = l4proto;
        } else if (fragmented) {
            protocol = l4proto;
        } else if (parse_l4(l4, end, l4proto, &protocol, &port) < 0) {
            return TC_ACT_SHOT;
        }
    } else {
        return TC_ACT_OK;
    }
    endpoint.family = family;
    int verdict = evaluate(direction, &endpoint, peer, family, protocol, port, fragmented);
    return verdict == 0 ? TC_ACT_SHOT : TC_ACT_OK;
}

/* Host-side veth ingress: packet originated in Pod => NetworkPolicy egress.
 * Host-side veth egress: packet is delivered to Pod => NetworkPolicy ingress. */
SEC("tc") int dolphin_ingress(struct __sk_buff *skb) { return handle(skb, DIR_EGRESS); }
SEC("tc") int dolphin_egress(struct __sk_buff *skb) { return handle(skb, DIR_INGRESS); }
char LICENSE[] SEC("license") = "Dual BSD/GPL";
