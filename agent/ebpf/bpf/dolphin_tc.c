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

#define MAX_RULES_PER_ENDPOINT 5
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

/* Per-CPU diagnostic counters. Each CPU updates its own value, avoiding
 * cross-CPU increment races while keeping the packet path lightweight. */
enum debug_counter_index {
    DBG_HANDLE_ENTERED = 0,
    DBG_IPV4_PARSED,
    DBG_ENDPOINT_FOUND,
    DBG_ENDPOINT_MISSED,
    DBG_INGRESS_ISOLATED,
    DBG_DEFAULT_DENY,
    DBG_TC_ACT_SHOT,
    DBG_COUNTER_MAX,
};

struct {
    __uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
    __uint(pinning, LIBBPF_PIN_BY_NAME);
    __uint(max_entries, DBG_COUNTER_MAX);
    __type(key, __u32);
    __type(value, __u64);
} debug_counters SEC(".maps");

static __always_inline void debug_count(__u32 index)
{
    __u64 *value = bpf_map_lookup_elem(&debug_counters, &index);
    if (value)
        (*value)++;
}

static __always_inline int debug_drop(void)
{
    debug_count(DBG_TC_ACT_SHOT);
    return TC_ACT_SHOT;
}

static __attribute__((always_inline)) int prefix_match(
    const __u8 *addr,
    const __u8 *prefix,
    __u32 bits)
{
    if (bits > 128)
        return 0;

    __u32 a0, a1, a2, a3;
    __u32 p0, p1, p2, p3;

    /*
     * Fixed-offset loads only.
     * Convert each word to network byte order so that
     * prefix bits are compared from the most significant bit.
     */
    __builtin_memcpy(&a0, addr + 0, 4);
    __builtin_memcpy(&a1, addr + 4, 4);
    __builtin_memcpy(&a2, addr + 8, 4);
    __builtin_memcpy(&a3, addr + 12, 4);

    __builtin_memcpy(&p0, prefix + 0, 4);
    __builtin_memcpy(&p1, prefix + 4, 4);
    __builtin_memcpy(&p2, prefix + 8, 4);
    __builtin_memcpy(&p3, prefix + 12, 4);

    a0 = __builtin_bswap32(a0);
    a1 = __builtin_bswap32(a1);
    a2 = __builtin_bswap32(a2);
    a3 = __builtin_bswap32(a3);

    p0 = __builtin_bswap32(p0);
    p1 = __builtin_bswap32(p1);
    p2 = __builtin_bswap32(p2);
    p3 = __builtin_bswap32(p3);

    __u32 n0 = bits > 32 ? 32 : bits;
    bits -= n0;

    __u32 n1 = bits > 32 ? 32 : bits;
    bits -= n1;

    __u32 n2 = bits > 32 ? 32 : bits;
    bits -= n2;

    __u32 n3 = bits;

    __u32 m0 = n0 == 0 ? 0 :
               n0 == 32 ? 0xffffffffU :
               0xffffffffU << (32 - n0);

    __u32 m1 = n1 == 0 ? 0 :
               n1 == 32 ? 0xffffffffU :
               0xffffffffU << (32 - n1);

    __u32 m2 = n2 == 0 ? 0 :
               n2 == 32 ? 0xffffffffU :
               0xffffffffU << (32 - n2);

    __u32 m3 = n3 == 0 ? 0 :
               n3 == 32 ? 0xffffffffU :
               0xffffffffU << (32 - n3);

    __u32 diff = 0;

    diff |= (a0 ^ p0) & m0;
    diff |= (a1 ^ p1) & m1;
    diff |= (a2 ^ p2) & m2;
    diff |= (a3 ^ p3) & m3;

    return diff == 0;
}

/* Packet attributes passed to the policy evaluator. Keeping this as one
 * argument permits a real BPF-to-BPF call on kernels supported by this agent. */
struct eval_context {
    struct ip_key endpoint;
    __u8 peer[16];
    __u32 direction;
    __u32 family;
    __u32 protocol;
    __u32 port;
    __u32 fragmented;
};

static __attribute__((noinline)) int rule_matches(struct rule_value *r,
                                                struct eval_context *ctx)
{
    if (r->direction != ctx->direction || r->family != ctx->family)
        return 0;
    if (!prefix_match(ctx->peer, r->peer, r->peer_prefix))
        return 0;
    if (r->protocol && r->protocol != ctx->protocol)
        return 0;
    if (r->port_start &&
        (ctx->port < r->port_start || ctx->port > r->port_end))
        return 0;
    return 1;
}

/* Returns 1 allow, 0 drop, -1 no decision.
 *
 * Deliberately use one bounded rule walk. The previous implementation walked
 * the same 256-entry map independently for Admin, standard, and Baseline
 * tiers. On older kernels this multiplied verifier state exploration. Rules
 * are sorted by tier/priority/order by the userspace compiler, so one walk
 * preserves first-match ordering while accumulating standard NP allows.
 */
static __attribute__((noinline)) int evaluate(struct eval_context *ctx)
{
    __u32 zero = 0;

    __u32 *generation =
        bpf_map_lookup_elem(&active_generation, &zero);
    if (!generation)
        return -1;

    struct ip_key epkey = ctx->endpoint;
    epkey.generation = *generation;

    struct endpoint_value *ep =
        bpf_map_lookup_elem(&endpoints, &epkey);
    if (!ep) {
        debug_count(DBG_ENDPOINT_MISSED);
        return -1;
    }
    debug_count(DBG_ENDPOINT_FOUND);
    if (ctx->direction == DIR_INGRESS &&
        (ep->flags & EP_INGRESS_ISOLATED))
        debug_count(DBG_INGRESS_ISOLATED);

    /* No fragment cache is maintained; fail closed for selected endpoints. */
    if (ctx->fragmented)
        return 0;

    __u32 *count = bpf_map_lookup_elem(&rule_counts, &epkey);
    __u32 rule_count = count ? *count : 0;

    if (rule_count > MAX_RULES_PER_ENDPOINT)
        return 0;

    int standard_allow = 0;
    int admin_finished = 0;
    int baseline_finished = 0;
    int baseline_decision = -1;

#pragma unroll
    for (__u32 i = 0; i < MAX_RULES_PER_ENDPOINT; i++) {
        if (i >= rule_count)
            continue;

        struct rule_key key = {
            .endpoint = epkey,
            .index = i,
        };

        struct rule_value *r =
            bpf_map_lookup_elem(&rules, &key);
        if (!r)
            continue;

        /*
         * Perform exactly one match evaluation per rule.
         * Tier-specific decisions below reuse this result.
         */
        int matched = rule_matches(r, ctx);

        if (r->tier == TIER_ADMIN) {
            if (admin_finished || !matched)
                continue;

            if (r->action == ACTION_ALLOW)
                return 1;

            if (r->action == ACTION_DENY)
                return 0;

            if (r->action == ACTION_PASS)
                admin_finished = 1;

            continue;
        }

        if (r->tier == TIER_STANDARD) {
            if (ctx->direction == DIR_INGRESS &&
                (ep->flags & EP_INGRESS_ISOLATED) &&
                matched &&
                r->action == ACTION_ALLOW) {
                standard_allow = 1;
            }

            continue;
        }

        if (r->tier == TIER_BASELINE &&
            !baseline_finished &&
            matched) {

            if (r->action == ACTION_ALLOW)
                baseline_decision = 1;
            else if (r->action == ACTION_DENY)
                baseline_decision = 0;

            baseline_finished = 1;
        }
    }

    /*
     * Standard NetworkPolicy isolation is an independent deny
     * boundary and cannot be overridden by Baseline policy.
     */
    if (ctx->direction == DIR_INGRESS &&
        (ep->flags & EP_INGRESS_ISOLATED)) {
        if (!standard_allow) {
            debug_count(DBG_DEFAULT_DENY);
            return 0;
        }
        return 1;
    }

    return baseline_decision;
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

static __attribute__((noinline)) int handle(struct __sk_buff *skb, __u32 direction)
{
    debug_count(DBG_HANDLE_ENTERED);
    void *data = (void *)(long)skb->data;
    void *end = (void *)(long)skb->data_end;
    struct ethhdr *eth = data;
    if ((void *)(eth + 1) > end) return debug_drop();
    __u16 type = __builtin_bswap16(eth->h_proto);
    struct eval_context ctx = {};
    ctx.direction = direction;
    __u8 l4proto = 0;

    if (type == ETH_P_IP) {
        struct iphdr *ip = data + sizeof(*eth);
        if ((void *)(ip + 1) > end || ip->ihl < 5) return debug_drop();
        __u32 ihl = ip->ihl * 4;
        if ((void *)ip + ihl > end) return debug_drop();
        debug_count(DBG_IPV4_PARSED);
        ctx.family = 4;
        __builtin_memcpy(ctx.endpoint.addr, direction == DIR_INGRESS ?
                         &ip->daddr : &ip->saddr, 4);
        __builtin_memcpy(ctx.peer, direction == DIR_INGRESS ?
                         &ip->saddr : &ip->daddr, 4);
        l4proto = ip->protocol;
        if ((__builtin_bswap16(ip->frag_off) & 0x1fff) != 0) {
            ctx.fragmented = 1;
            ctx.protocol = l4proto;
        } else if (parse_l4((void *)ip + ihl, end, l4proto, &ctx.protocol, &ctx.port) < 0) {
            return debug_drop();
        }
    } else if (type == ETH_P_IPV6) {
        struct ipv6hdr *ip6 = data + sizeof(*eth);
        if ((void *)(ip6 + 1) > end) return debug_drop();
        ctx.family = 6;
        __builtin_memcpy(ctx.endpoint.addr, direction == DIR_INGRESS ?
                         &ip6->daddr : &ip6->saddr, 16);
        __builtin_memcpy(ctx.peer, direction == DIR_INGRESS ?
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
                if ((void *)(opt + 1) > end) return debug_drop();
                __u32 len = ((__u32)opt->hdrlen + 1) * 8;
                if (l4 + len > end) return debug_drop();
                l4proto = opt->nexthdr;
                l4 += len;
            } else if (l4proto == IPPROTO_FRAGMENT) {
                struct dolphin_frag_hdr { __u8 nexthdr; __u8 reserved; __be16 frag_off; __be32 identification; } *frag = l4;
                if ((void *)(frag + 1) > end) return debug_drop();
                if ((__builtin_bswap16(frag->frag_off) & 0xfff8) != 0)
                    ctx.fragmented = 1;
                l4proto = frag->nexthdr;
                l4 += sizeof(*frag);
                if (ctx.fragmented)
                    break;
            } else if (l4proto == IPPROTO_AH) {
                struct ip_auth_hdr *ah = l4;
                if ((void *)(ah + 1) > end) return debug_drop();
                __u32 len = ((__u32)ah->hdrlen + 2) * 4;
                if (l4 + len > end) return debug_drop();
                l4proto = ah->nexthdr;
                l4 += len;
            } else {
                break;
            }
        }
        if (l4proto == IPPROTO_HOPOPTS || l4proto == IPPROTO_ROUTING ||
            l4proto == IPPROTO_DSTOPTS || l4proto == IPPROTO_FRAGMENT ||
            l4proto == IPPROTO_AH) {
            ctx.fragmented = 1; /* Deep extension chain: selected endpoints fail closed. */
            ctx.protocol = l4proto;
        } else if (ctx.fragmented) {
            ctx.protocol = l4proto;
        } else if (parse_l4(l4, end, l4proto, &ctx.protocol, &ctx.port) < 0) {
            return debug_drop();
        }
    } else {
        return TC_ACT_OK;
    }
    ctx.endpoint.family = ctx.family;
    int verdict = evaluate(&ctx);
    if (verdict == 0)
        return debug_drop();
    return TC_ACT_OK;
}

/* Host-side veth ingress: packet originated in Pod => NetworkPolicy egress.
 * Host-side veth egress: packet is delivered to Pod => NetworkPolicy ingress. */
SEC("tc") int dolphin_ingress(struct __sk_buff *skb) { return handle(skb, DIR_EGRESS); }
SEC("tc") int dolphin_egress(struct __sk_buff *skb) { return handle(skb, DIR_INGRESS); }
char LICENSE[] SEC("license") = "Dual BSD/GPL";