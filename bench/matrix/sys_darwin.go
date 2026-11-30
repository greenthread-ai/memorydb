package main

/*
#include <mach/mach.h>
#include <sys/resource.h>

static unsigned long long mem_phys_footprint(void) {
    task_vm_info_data_t info;
    mach_msg_type_number_t count = TASK_VM_INFO_COUNT;
    if (task_info(mach_task_self(), TASK_VM_INFO, (task_info_t)&info, &count) != KERN_SUCCESS) {
        return 0;
    }
    return info.phys_footprint;
}

static unsigned long long mem_max_rss(void) {
    struct rusage ru;
    if (getrusage(RUSAGE_SELF, &ru) != 0) {
        return 0;
    }
    return (unsigned long long)ru.ru_maxrss; // bytes on Darwin
}
*/
import "C"

import (
	"os/exec"
	"strconv"
	"strings"
)

// physFootprint is the process physical footprint (what Activity Monitor
// reports as Memory), including GPU-visible shared buffers.
func physFootprint() uint64 { return uint64(C.mem_phys_footprint()) }

// maxRSS is the peak resident set size of this process.
func maxRSS() uint64 { return uint64(C.mem_max_rss()) }

// availableBytes approximates memory obtainable without swapping:
// free + inactive + speculative pages.
func availableBytes() uint64 {
	out, err := exec.Command("vm_stat").Output()
	if err != nil {
		return 0
	}
	var page uint64 = 16384
	var pages uint64
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "page size of") {
			f := strings.Fields(l)
			for i, w := range f {
				if w == "of" && i+1 < len(f) {
					if v, err := strconv.ParseUint(f[i+1], 10, 64); err == nil {
						page = v
					}
				}
			}
		}
		for _, k := range []string{"Pages free:", "Pages inactive:", "Pages speculative:"} {
			if strings.HasPrefix(l, k) {
				v, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(l, k)), "."), 10, 64)
				pages += v
			}
		}
	}
	return pages * page
}

// swapUsedBytes parses `sysctl vm.swapusage`.
func swapUsedBytes() uint64 {
	out, err := exec.Command("sysctl", "-n", "vm.swapusage").Output()
	if err != nil {
		return 0
	}
	f := strings.Fields(string(out))
	for i, w := range f {
		if w == "used" && i+2 < len(f) {
			s := strings.TrimSuffix(f[i+2], "M")
			v, err := strconv.ParseFloat(s, 64)
			if err == nil {
				return uint64(v * 1024 * 1024)
			}
		}
	}
	return 0
}

func thermalState() string {
	out, err := exec.Command("pmset", "-g", "therm").CombinedOutput()
	if err != nil {
		return "unknown"
	}
	var parts []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " | ")
}
