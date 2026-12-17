/*
 * kmod.h: the parts of the emulator that the tests drive directly: the per-device event
 * generator and the non-blocking frame send. kmod_sim.c adds the socket and the poll() loop.
 */
#ifndef DRONEWATCH_KMOD_H
#define DRONEWATCH_KMOD_H

#include <stdint.h>

#include "kevent.h"
#include "kproto.h"

/* Most events one device generates in one tick; kdev_tick's out array must hold this many. */
#define KDEV_MAX_EVENTS 256

struct anomaly;

/* One emulated device. Zero it, then call kdev_init. */
struct kdev {
	uint32_t seq;   /* the last seq handed out; the first event gets 1 */
	uint32_t mode;  /* KMODE_* */
	uint64_t rng;   /* xorshift64* state, never 0 */

	/* The anomaly sequence in progress (anomalous mode), or none when anomaly is NULL. */
	const struct anomaly *anomaly;
	uint64_t flow_id;      /* shared by every event of the sequence */
	int step;              /* index of its next event */
	int64_t step_wait_ns;  /* time left before that event is due */
};

void kdev_init(struct kdev *d, uint64_t seed);

/*
 * kdev_tick generates the events device d produces over the last dt_ns, stamps them with
 * now_ns (CLOCK_REALTIME), writes them to out (at most max) and returns how many. Every event
 * takes the next seq, whether or not it is ever sent: an event lost later shows up as a gap.
 */
int kdev_tick(struct kdev *d, uint64_t now_ns, uint64_t dt_ns, struct kevent *out, int max);

/* kevent_msg formats the event's message: always NUL-terminated, truncated to 95 bytes. */
void kevent_msg(struct kevent *ev, const char *fmt, ...) __attribute__((format(printf, 2, 3)));

/* kframe_send's results besides 0 (sent). */
enum { KSEND_FULL = 1, KSEND_ERROR = -1 };

/*
 * kframe_send sends one event as a kframe without ever blocking. It returns 0 when sent,
 * KSEND_FULL when the socket buffer is full and the event was dropped (the reader is too slow),
 * and KSEND_ERROR, with errno set, when the connection is broken.
 */
int kframe_send(int fd, uint32_t device, const struct kevent *ev);

#endif /* DRONEWATCH_KMOD_H */
