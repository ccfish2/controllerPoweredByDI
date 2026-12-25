// SPDX-License-Identifier: Apache-2.0
// CO-RE TC program for validating the Node Agent's kernel loading/attachment path.
#include <linux/bpf.h>
#include <linux/pkt_cls.h>
#include <bpf/bpf_helpers.h>

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 16384);
    __type(key, __u32);   // host interface ifindex
    __type(value, __u32); // TC_ACT_* verdict
} if_policy SEC(".maps");

static __always_inline int dolphin_verdict(struct __sk_buff *skb)
{
    __u32 ifindex = skb->ifindex;
    __u32 *verdict = bpf_map_lookup_elem(&if_policy, &ifindex);

    if (!verdict)
        return TC_ACT_OK;

    return *verdict == TC_ACT_SHOT ? TC_ACT_SHOT : TC_ACT_OK;
}

SEC("tc") int dolphin_ingress(struct __sk_buff *skb) { return dolphin_verdict(skb); }
SEC("tc") int dolphin_egress(struct __sk_buff *skb) { return dolphin_verdict(skb); }
char LICENSE[] SEC("license") = "Dual BSD/GPL";
