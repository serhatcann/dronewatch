/*
 * Tests for the generator and the frame send (`make test`, built with ASan and UBSan).
 * Time is simulated: each tick passes a 10 ms dt, as kmod_sim's loop does.
 */
#include <errno.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#include "kmod.h"

#define TICK_NS 10000000ULL
#define T0_NS 1797415200000000000ULL

static int failures;

#define CHECK(cond, ...)                                                             \
	do {                                                                         \
		if (!(cond)) {                                                       \
			failures++;                                                  \
			fprintf(stderr, "%s:%d: %s: ", __FILE__, __LINE__, #cond);    \
			fprintf(stderr, __VA_ARGS__);                                \
			fputc('\n', stderr);                                         \
		}                                                                    \
	} while (0)

/* run ticks a device in mode for secs simulated seconds and returns its events (caller frees). */
static struct kevent *run(uint32_t mode, uint64_t seed, int secs, int *count)
{
	int ticks = secs * 100, cap = 1024, n = 0;
	struct kevent *all = malloc(sizeof(*all) * (size_t)cap);
	struct kevent buf[KDEV_MAX_EVENTS];
	struct kdev d;

	if (!all)
		abort();
	kdev_init(&d, seed);
	d.mode = mode;
	for (int t = 0; t < ticks; t++) {
		int k = kdev_tick(&d, T0_NS + (uint64_t)t * TICK_NS, TICK_NS, buf, KDEV_MAX_EVENTS);

		if (n + k > cap) {
			cap *= 2;
			all = realloc(all, sizeof(*all) * (size_t)cap);
			if (!all)
				abort();
		}
		memcpy(all + n, buf, sizeof(*buf) * (size_t)k);
		n += k;
	}
	*count = n;
	return all;
}

static void count_levels(const struct kevent *evs, int n, int levels[8])
{
	memset(levels, 0, sizeof(int) * 8);
	for (int i = 0; i < n; i++)
		levels[evs[i].log_level]++;
}

static int terminated(const struct kevent *ev)
{
	return memchr(ev->message, '\0', sizeof(ev->message)) != NULL;
}

static void test_seq_increases_per_device(void)
{
	for (uint32_t mode = 0; mode < KMODE_SILENT; mode++) {
		int n;
		struct kevent *evs = run(mode, 7, 30, &n);

		CHECK(n > 0, "mode %u: no events", mode);
		for (int i = 0; i < n; i++)
			CHECK(evs[i].seq == (uint32_t)i + 1, "mode %u: event %d has seq %u", mode, i, evs[i].seq);
		free(evs);
	}

	/* Two devices count independently. */
	struct kdev a, b;
	struct kevent buf[KDEV_MAX_EVENTS];
	int na = 0, nb = 0;

	kdev_init(&a, 1);
	kdev_init(&b, 2);
	a.mode = b.mode = KMODE_BURST;
	for (int t = 0; t < 10; t++) {
		na += kdev_tick(&a, T0_NS, TICK_NS, buf, KDEV_MAX_EVENTS);
		nb += kdev_tick(&b, T0_NS, TICK_NS, buf, KDEV_MAX_EVENTS);
	}
	CHECK(a.seq == (uint32_t)na && b.seq == (uint32_t)nb, "seq a=%u/%d b=%u/%d", a.seq, na, b.seq, nb);
}

static void test_nominal_is_sparse_and_quiet(void)
{
	int n, lv[8];
	struct kevent *evs = run(KMODE_NOMINAL, 11, 600, &n);

	count_levels(evs, n, lv);
	/* about 0.3 events/s: 180 expected in 10 minutes */
	CHECK(n > 120 && n < 240, "%d events in 600 s", n);
	CHECK(lv[KLVL_DEBUG] > 0 && lv[KLVL_INFO] > 0 && lv[KLVL_NOTICE] > 0, "levels missing");
	CHECK(lv[KLVL_DEBUG] + lv[KLVL_INFO] + lv[KLVL_NOTICE] == n, "nominal emitted WARN or worse");
	for (int i = 0; i < n; i++)
		CHECK(terminated(&evs[i]) && evs[i].timestamp_ns >= T0_NS, "event %d", i);
	free(evs);
}

/* Every anomaly is WARN -> ERR -> CRIT under one flow_id, one second apart. */
static void test_anomalous_sequences_share_a_flow_id(void)
{
	int n, k = 0, lv[8];
	struct kevent *evs = run(KMODE_ANOMALOUS, 13, 600, &n);
	const uint8_t want[3] = { KLVL_WARNING, KLVL_ERR, KLVL_CRIT };
	uint64_t flow = 0, prev_ts = 0;

	count_levels(evs, n, lv);
	CHECK(lv[KLVL_WARNING] >= 10, "only %d anomalies in 600 s", lv[KLVL_WARNING]);
	CHECK(lv[KLVL_WARNING] - lv[KLVL_CRIT] <= 1, "WARN %d, CRIT %d: sequences cut short",
	      lv[KLVL_WARNING], lv[KLVL_CRIT]);
	CHECK(lv[KLVL_DEBUG] > 0, "no nominal background");
	for (int i = 0; i < n; i++) {
		const struct kevent *ev = &evs[i];

		if (ev->log_level > KLVL_WARNING)
			continue;  /* nominal background */
		CHECK(ev->log_level == want[k % 3], "anomaly event %d is level %u", k, ev->log_level);
		if (k % 3 == 0) {
			flow = ev->flow_id;
		} else {
			CHECK(ev->flow_id == flow, "anomaly event %d changed flow_id", k);
			CHECK(ev->timestamp_ns - prev_ts >= 1000000000ULL, "steps less than 1 s apart");
		}
		CHECK(ev->log_level == KLVL_WARNING || ev->error_code < 0, "ERR/CRIT without an error code");
		prev_ts = ev->timestamp_ns;
		k++;
	}
	free(evs);
}

static void test_burst_is_mostly_debug_with_errors(void)
{
	int n, lv[8];
	struct kevent *evs = run(KMODE_BURST, 17, 5, &n);

	count_levels(evs, n, lv);
	CHECK(n > 9000 && n < 11000, "%d events in 5 s; want about 2000/s", n);
	CHECK(lv[KLVL_ERR] > 0 && lv[KLVL_ERR] < n / 20, "%d ERR of %d", lv[KLVL_ERR], n);
	CHECK(lv[KLVL_DEBUG] + lv[KLVL_ERR] == n, "burst emitted other levels");
	free(evs);
}

static void test_silent_emits_nothing(void)
{
	int n;
	struct kevent *evs = run(KMODE_SILENT, 19, 60, &n);

	CHECK(n == 0, "silent emitted %d events", n);
	free(evs);
}

/* A full out array never overflows; the events that don't fit are never numbered. */
static void test_tick_respects_max(void)
{
	struct kevent buf[4];
	struct kdev d;
	int n;

	kdev_init(&d, 23);
	d.mode = KMODE_BURST;
	n = kdev_tick(&d, T0_NS, 1000000000ULL, buf, 4);
	CHECK(n == 4 && d.seq == 4, "n=%d seq=%u", n, d.seq);
}

static void test_message_is_truncated_and_terminated(void)
{
	struct kevent ev;
	char longmsg[300];

	memset(&ev, 'z', sizeof(ev));
	memset(longmsg, 'x', sizeof(longmsg) - 1);
	longmsg[sizeof(longmsg) - 1] = '\0';
	kevent_msg(&ev, "%s", longmsg);
	CHECK(strlen(ev.message) == sizeof(ev.message) - 1, "length %zu", strlen(ev.message));
	CHECK(ev.message[sizeof(ev.message) - 1] == '\0', "not terminated");
	CHECK(strspn(ev.message, "x") == sizeof(ev.message) - 1, "content changed");

	kevent_msg(&ev, "short %d", 1);
	CHECK(strcmp(ev.message, "short 1") == 0, "got %s", ev.message);
}

/*
 * A client that stops reading: sends fail with KSEND_FULL instead of blocking, seq keeps
 * counting, and once the client reads again it sees the loss as a gap.
 */
static void test_full_socket_drops_and_leaves_a_gap(void)
{
	int sv[2], n, sent = 0, dropped = 0;
	struct kdev d;
	struct kevent buf[KDEV_MAX_EVENTS];
	struct kframe f;
	uint32_t last_sent = 0, expect = 1;
	ssize_t r;

	CHECK(socketpair(AF_UNIX, SOCK_SEQPACKET, 0, sv) == 0, "socketpair: %s", strerror(errno));
	kdev_init(&d, 29);
	d.mode = KMODE_BURST;

	/* Fill the buffer: a blocking socket, yet kframe_send must never block. */
	for (int t = 0; t < 1000 && dropped == 0; t++) {
		n = kdev_tick(&d, T0_NS, TICK_NS, buf, KDEV_MAX_EVENTS);
		for (int j = 0; j < n; j++) {
			int res = kframe_send(sv[0], 3, &buf[j]);

			if (res == 0) {
				sent++;
				last_sent = buf[j].seq;
			} else {
				CHECK(res == KSEND_FULL, "send: %d (%s)", res, strerror(errno));
				dropped++;
			}
		}
	}
	CHECK(dropped > 0 && sent > 0, "sent %d, dropped %d", sent, dropped);

	/* The reader catches up: every sent frame is there, whole and in order. */
	while ((r = recv(sv[1], &f, sizeof(f), MSG_DONTWAIT)) > 0) {
		CHECK(r == (ssize_t)sizeof(f) && f.device == 3, "frame of %zd bytes for device %u", r, f.device);
		CHECK(f.ev.seq == expect, "seq %u; want %u", f.ev.seq, expect);
		expect++;
	}
	CHECK(expect - 1 == last_sent, "read up to %u; sent up to %u", expect - 1, last_sent);

	/* The next send works again, and its seq jumps over the dropped events. */
	n = kdev_tick(&d, T0_NS, TICK_NS, buf, KDEV_MAX_EVENTS);
	CHECK(n > 0 && kframe_send(sv[0], 3, &buf[0]) == 0, "send after drain failed");
	CHECK(recv(sv[1], &f, sizeof(f), MSG_DONTWAIT) == (ssize_t)sizeof(f), "no frame after drain");
	CHECK(f.ev.seq > last_sent + (uint32_t)dropped, "seq %u after %u sent and %d dropped",
	      f.ev.seq, last_sent, dropped);

	/* A client that has gone away is an error, not a SIGPIPE. */
	close(sv[1]);
	CHECK(kframe_send(sv[0], 3, &buf[0]) == KSEND_ERROR, "send to a closed peer succeeded");
	close(sv[0]);
}

int main(void)
{
	test_seq_increases_per_device();
	test_nominal_is_sparse_and_quiet();
	test_anomalous_sequences_share_a_flow_id();
	test_burst_is_mostly_debug_with_errors();
	test_silent_emits_nothing();
	test_tick_respects_max();
	test_message_is_truncated_and_terminated();
	test_full_socket_drops_and_leaves_a_gap();
	if (failures) {
		fprintf(stderr, "FAIL: %d checks failed\n", failures);
		return 1;
	}
	printf("ok: kmod tests passed\n");
	return 0;
}
