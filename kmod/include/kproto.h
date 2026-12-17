/*
 * kproto.h: the socket protocol between kmod and the agent (PLAN.md §3.1). kevent.h stays frozen;
 * this header wraps it for the wire.
 *
 * kmod listens on a Unix SOCK_SEQPACKET socket. Every send and recv moves exactly one whole
 * message, so neither side needs framing code. The Go side (go/internal/agent/kbridge) decodes
 * these bytes field by field: change them here, in PLAN.md §3.1, and in Go together.
 */
#ifndef DRONEWATCH_KPROTO_H
#define DRONEWATCH_KPROTO_H

#include <stddef.h>
#include <stdint.h>

#include "kevent.h"

#define KMOD_SOCKET_PATH "/run/kmod/kmod.sock"

/* A device's mode, set by the agent: an ioctl-style knob. */
enum { KMODE_NOMINAL, KMODE_ANOMALOUS, KMODE_BURST, KMODE_SILENT, KMODE_COUNT };

/* kmod -> agent: one message per event. Device n is drone drn-(n+1). */
struct kframe {
	uint32_t device;
	uint32_t reserved;
	struct kevent ev;
};
_Static_assert(sizeof(struct kframe) == 136, "kframe ABI");
_Static_assert(offsetof(struct kframe, ev) == 8, "kframe ABI");

/* agent -> kmod: sets one device's mode (KMODE_*). */
struct kctl {
	uint32_t device;
	uint32_t mode;
};
_Static_assert(sizeof(struct kctl) == 8, "kctl ABI");

#endif /* DRONEWATCH_KPROTO_H */
