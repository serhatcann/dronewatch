package main

import "time"

const (
	reportInterval = 2 * time.Second
	firmwareVer    = "1.4.2"
	kmodSocket     = "/run/kmod/kmod.sock" // on a volume shared with the kmod container
	defaultMix     = "nominal:85,anomalous:10,flaky:5"
)
