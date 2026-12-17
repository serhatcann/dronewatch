/*
 * kmod_sim: the emulated kernel module (PLAN.md §3.1, Phase 4).
 *
 *   kmod_sim [--devices N] [--path SOCKET]
 *
 * One thread, one poll() loop with a TICK_MS timeout. It listens on a Unix SOCK_SEQPACKET
 * socket and serves one client at a time; the client sets each device's mode with kctl
 * messages. Every tick, each device generates its events (kmod.c), whether or not a client is
 * connected, and each event goes out as one kframe. Sends never block: when the client's
 * socket buffer is full the event is dropped, and the client sees the loss as a gap in seq.
 * SIGTERM or SIGINT removes the socket file and exits cleanly.
 */
#include <errno.h>
#include <getopt.h>
#include <poll.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>

#include "kmod.h"

#define TICK_MS 10
#define TICK_NS (TICK_MS * 1000000ULL)
#define MAX_DT_NS 1000000000ULL      /* a stalled loop doesn't make up for more than 1 s */
#define REPORT_NS 10000000000ULL     /* how often to report dropped events */
#define MAX_DEVICES 100000

static volatile sig_atomic_t stopping;

static void on_signal(int sig)
{
	(void)sig;
	stopping = 1;
}

static uint64_t now_ns(clockid_t clock)
{
	struct timespec ts;

	clock_gettime(clock, &ts);
	return (uint64_t)ts.tv_sec * 1000000000ULL + (uint64_t)ts.tv_nsec;
}

/* listen_on binds a fresh socket at path, replacing a stale file left by a crash. */
static int listen_on(const char *path)
{
	struct sockaddr_un addr = { .sun_family = AF_UNIX };
	int fd;

	if (strlen(path) >= sizeof(addr.sun_path)) {
		fprintf(stderr, "kmod: socket path too long: %s\n", path);
		return -1;
	}
	strcpy(addr.sun_path, path);
	fd = socket(AF_UNIX, SOCK_SEQPACKET, 0);
	if (fd < 0) {
		perror("kmod: socket");
		return -1;
	}
	if (unlink(path) < 0 && errno != ENOENT)
		perror("kmod: unlink stale socket");
	if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)) < 0 || listen(fd, 1) < 0) {
		perror("kmod: bind/listen");
		close(fd);
		return -1;
	}
	return fd;
}

/*
 * read_controls applies every kctl message waiting on the client socket. It returns 0 when the
 * client has gone away. Messages for unknown devices or modes are ignored.
 */
static int read_controls(int fd, struct kdev *devs, uint32_t ndev)
{
	struct kctl c;

	for (;;) {
		ssize_t n = recv(fd, &c, sizeof(c), MSG_DONTWAIT);

		if (n == 0)
			return 0;
		if (n < 0)
			return errno == EAGAIN || errno == EINTR;
		if (n == (ssize_t)sizeof(c) && c.device < ndev && c.mode < KMODE_COUNT)
			devs[c.device].mode = c.mode;
	}
}

static int parse_args(int argc, char **argv, long *ndev, const char **path)
{
	static const struct option opts[] = {
		{ "devices", required_argument, NULL, 'd' },
		{ "path", required_argument, NULL, 'p' },
		{ NULL, 0, NULL, 0 },
	};
	int c;

	while ((c = getopt_long(argc, argv, "", opts, NULL)) != -1) {
		char *end;

		switch (c) {
		case 'd':
			*ndev = strtol(optarg, &end, 10);
			if (*end != '\0' || *ndev < 1 || *ndev > MAX_DEVICES) {
				fprintf(stderr, "kmod: --devices must be 1..%d\n", MAX_DEVICES);
				return -1;
			}
			break;
		case 'p':
			*path = optarg;
			break;
		default:
			fprintf(stderr, "usage: kmod_sim [--devices N] [--path SOCKET]\n");
			return -1;
		}
	}
	return 0;
}

int main(int argc, char **argv)
{
	long ndev = 5;
	const char *path = KMOD_SOCKET_PATH;
	struct sigaction sa = { .sa_handler = on_signal };  /* no SA_RESTART: poll returns EINTR */
	static struct kevent evs[KDEV_MAX_EVENTS];
	struct kdev *devs;
	uint64_t seed, last, last_report, sent = 0, dropped = 0;
	int lfd, cfd = -1;

	if (parse_args(argc, argv, &ndev, &path) < 0)
		return 2;
	devs = calloc((size_t)ndev, sizeof(*devs));
	if (!devs) {
		perror("kmod: calloc");
		return 1;
	}
	seed = now_ns(CLOCK_REALTIME);
	for (long i = 0; i < ndev; i++)
		kdev_init(&devs[i], seed + (uint64_t)i);

	lfd = listen_on(path);
	if (lfd < 0) {
		free(devs);
		return 1;
	}
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGINT, &sa, NULL);
	fprintf(stderr, "kmod: listening on %s, %ld devices\n", path, ndev);

	last = last_report = now_ns(CLOCK_MONOTONIC);
	while (!stopping) {
		/* Wait for the listener while no client is connected, then for the client's kctl. */
		struct pollfd pfd = { .fd = cfd >= 0 ? cfd : lfd, .events = POLLIN };
		uint64_t now, dt, wall;

		if (poll(&pfd, 1, TICK_MS) < 0 && errno != EINTR) {
			perror("kmod: poll");
			break;
		}
		if (pfd.revents && cfd < 0) {
			cfd = accept(lfd, NULL, NULL);
			if (cfd >= 0)
				fprintf(stderr, "kmod: client connected\n");
		} else if (pfd.revents && !read_controls(cfd, devs, (uint32_t)ndev)) {
			fprintf(stderr, "kmod: client disconnected\n");
			close(cfd);
			cfd = -1;
		}

		now = now_ns(CLOCK_MONOTONIC);
		if (now - last < TICK_NS)
			continue;
		dt = now - last < MAX_DT_NS ? now - last : MAX_DT_NS;
		last = now;
		wall = now_ns(CLOCK_REALTIME);
		for (long i = 0; i < ndev; i++) {
			int n = kdev_tick(&devs[i], wall, dt, evs, KDEV_MAX_EVENTS);

			for (int j = 0; j < n && cfd >= 0; j++) {
				int r = kframe_send(cfd, (uint32_t)i, &evs[j]);

				if (r == 0) {
					sent++;
				} else if (r == KSEND_FULL) {
					dropped++;
				} else {
					perror("kmod: send");
					close(cfd);
					cfd = -1;
				}
			}
		}
		if (now - last_report >= REPORT_NS) {
			if (dropped > 0)
				fprintf(stderr, "kmod: sent %llu, dropped %llu events (client too slow)\n",
					(unsigned long long)sent, (unsigned long long)dropped);
			sent = dropped = 0;
			last_report = now;
		}
	}

	fprintf(stderr, "kmod: stopping\n");
	if (cfd >= 0)
		close(cfd);
	close(lfd);
	unlink(path);
	free(devs);
	return 0;
}
