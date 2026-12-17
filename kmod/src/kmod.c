/*
 * kmod.c: the device event generator and the non-blocking frame send.
 *
 * Each device draws its events from a small table for its mode:
 *   nominal    sparse DEBUG/INFO/NOTICE, about NOMINAL_RATE events/s;
 *   anomalous  the nominal background plus WARN -> ERR -> CRIT sequences that share a flow_id;
 *   burst      BURST_RATE DEBUG lines per second with ERR mixed in;
 *   silent     nothing.
 * Every device has its own seeded random state, so a test run is deterministic.
 */
#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>

#include "kmod.h"

#define ARRAY_LEN(a) (sizeof(a) / sizeof((a)[0]))

#define NOMINAL_RATE 0.3     /* events per second */
#define ANOMALY_RATE 0.05    /* sequences started per second while none is in progress */
#define ANOMALY_STEPS 3
#define ANOMALY_STEP_NS 1000000000LL  /* between the events of one sequence */
#define BURST_RATE 2000.0    /* events per second */

/* An event a device can emit. Its message takes one number, drawn from [lo, hi]. */
struct sample {
	int weight;  /* chance in percent of being picked from its table */
	uint8_t level;
	int32_t code;
	const char *fmt;
	unsigned lo, hi;
};

/* One anomaly: a warning that escalates to an error, then to a critical failure. */
struct anomaly {
	struct sample step[ANOMALY_STEPS];
};

static const struct sample nominal[] = {
	{ 35, KLVL_DEBUG, 0, "imu: gyro drift %u mdeg/s", 4, 20 },
	{ 15, KLVL_DEBUG, 0, "baro: altitude correction %u cm", 1, 40 },
	{ 30, KLVL_INFO, 0, "radio: link quality %u%%", 85, 99 },
	{ 20, KLVL_NOTICE, 0, "gps: %u satellites in view", 9, 14 },
};

static const struct anomaly anomalies[] = {
	{ {
		{ 0, KLVL_WARNING, 0, "thermal: motor2 %uC above trip point", 88, 97 },
		{ 0, KLVL_ERR, -5, "esc2: overcurrent trip, retry %u", 1, 3 },
		{ 0, KLVL_CRIT, -5, "esc2: motor2 disabled after %u trips, entering failsafe", 3, 3 },
	} },
	{ {
		{ 0, KLVL_WARNING, 0, "pmic: cell 3 voltage sag to %u mV", 3250, 3350 },
		{ 0, KLVL_ERR, -34, "pmic: brownout on 5V rail at %u mV", 4300, 4600 },
		{ 0, KLVL_CRIT, -34, "pmic: battery protection cutoff at %u mV", 3000, 3100 },
	} },
	{ {
		{ 0, KLVL_WARNING, 0, "radio: link quality down to %u%%", 10, 25 },
		{ 0, KLVL_ERR, -110, "radio: rx timeout, retry %u", 1, 3 },
		{ 0, KLVL_CRIT, -67, "radio: link lost for %u ms, return-to-home armed", 3000, 5000 },
	} },
};

static const struct sample burst[] = {
	{ 99, KLVL_DEBUG, 0, "imu: raw sample %u", 0, 65535 },
	{ 1, KLVL_ERR, -75, "spi1: dma fifo overrun, %u samples lost", 1, 64 },
};

/* The events of one kdev_tick call. */
struct batch {
	struct kevent *out;
	int n, max;
	uint64_t now_ns;
};

/* xorshift64*: small, fast, and good enough to pick log lines. */
static uint64_t next(struct kdev *d)
{
	uint64_t x = d->rng;

	x ^= x >> 12;
	x ^= x << 25;
	x ^= x >> 27;
	d->rng = x;
	return x * 0x2545f4914f6cdd1dULL;
}

static double uniform(struct kdev *d)
{
	return (double)(next(d) >> 11) * 0x1.0p-53;
}

/*
 * due returns how many events a source of rate events/s produces in dt_ns: the expected
 * count, rounded up or down at random so that the average comes out exact. A device at
 * 0.3 events/s thus emits at random moments rather than every 3.3 s in step with the others.
 */
static int due(struct kdev *d, double rate, uint64_t dt_ns)
{
	double x = rate * (double)dt_ns / 1e9;
	int n;

	if (x > KDEV_MAX_EVENTS)
		x = KDEV_MAX_EVENTS;
	n = (int)x;
	if (uniform(d) < x - n)
		n++;
	return n;
}

void kdev_init(struct kdev *d, uint64_t seed)
{
	/* splitmix64 spreads nearby seeds (consecutive devices) over the whole state space. */
	uint64_t z = seed + 0x9e3779b97f4a7c15ULL;

	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
	z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
	z ^= z >> 31;
	memset(d, 0, sizeof(*d));
	d->rng = z ? z : 1;
}

void kevent_msg(struct kevent *ev, const char *fmt, ...)
{
	va_list ap;

	va_start(ap, fmt);
	vsnprintf(ev->message, sizeof(ev->message), fmt, ap);  /* truncates and terminates */
	va_end(ap);
}

/* emit appends one event to b and gives it the device's next seq. It returns 0 when b is full. */
static int emit(struct kdev *d, struct batch *b, const struct sample *s, uint64_t flow_id)
{
	struct kevent *ev;

	if (b->n >= b->max)
		return 0;
	ev = &b->out[b->n++];
	memset(ev, 0, sizeof(*ev));
	ev->timestamp_ns = b->now_ns;
	ev->flow_id = flow_id;
	ev->seq = ++d->seq;
	ev->error_code = s->code;
	ev->log_level = s->level;
	kevent_msg(ev, s->fmt, s->lo + (unsigned)(next(d) % (s->hi - s->lo + 1)));
	return 1;
}

static const struct sample *pick(struct kdev *d, const struct sample *table, size_t len)
{
	int r = (int)(next(d) % 100);

	for (size_t i = 0; i < len; i++) {
		if (r < table[i].weight)
			return &table[i];
		r -= table[i].weight;
	}
	return &table[0];
}

/* emit_random emits the events due at rate, each with its own flow_id. */
static void emit_random(struct kdev *d, struct batch *b, const struct sample *table, size_t len,
			double rate, uint64_t dt_ns)
{
	for (int i = due(d, rate, dt_ns); i > 0; i--)
		if (!emit(d, b, pick(d, table, len), next(d)))
			return;
}

/* anomaly_tick starts an anomaly sequence now and then, and emits its steps one second apart. */
static void anomaly_tick(struct kdev *d, struct batch *b, uint64_t dt_ns)
{
	if (!d->anomaly) {
		if (due(d, ANOMALY_RATE, dt_ns) == 0)
			return;
		d->anomaly = &anomalies[next(d) % ARRAY_LEN(anomalies)];
		d->flow_id = next(d);
		d->step = 0;
		d->step_wait_ns = 0;
	}
	d->step_wait_ns -= (int64_t)dt_ns;
	if (d->step_wait_ns > 0)
		return;
	if (!emit(d, b, &d->anomaly->step[d->step], d->flow_id))
		return;  /* no room in this tick: try again in the next */
	d->step_wait_ns = ANOMALY_STEP_NS;
	if (++d->step == ANOMALY_STEPS)
		d->anomaly = NULL;
}

int kdev_tick(struct kdev *d, uint64_t now_ns, uint64_t dt_ns, struct kevent *out, int max)
{
	struct batch b = { .out = out, .max = max, .now_ns = now_ns };

	switch (d->mode) {
	case KMODE_NOMINAL:
		emit_random(d, &b, nominal, ARRAY_LEN(nominal), NOMINAL_RATE, dt_ns);
		break;
	case KMODE_ANOMALOUS:
		emit_random(d, &b, nominal, ARRAY_LEN(nominal), NOMINAL_RATE, dt_ns);
		anomaly_tick(d, &b, dt_ns);
		break;
	case KMODE_BURST:
		emit_random(d, &b, burst, ARRAY_LEN(burst), BURST_RATE, dt_ns);
		break;
	default:  /* KMODE_SILENT */
		break;
	}
	return b.n;
}

int kframe_send(int fd, uint32_t device, const struct kevent *ev)
{
	struct kframe f = { .device = device, .ev = *ev };
	ssize_t n = send(fd, &f, sizeof(f), MSG_DONTWAIT | MSG_NOSIGNAL);

	if (n == (ssize_t)sizeof(f))
		return 0;
	if (n < 0 && errno == EAGAIN)
		return KSEND_FULL;
	if (n >= 0)
		errno = EMSGSIZE;  /* SOCK_SEQPACKET sends whole messages; a short send is a broken socket */
	return KSEND_ERROR;
}
