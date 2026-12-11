package netemtest

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/tmc/fuzztape"
)

// An Impairment is one netem qdisc configuration. The zero value impairs
// nothing.
type Impairment struct {
	Delay   time.Duration // one-way delay added to every packet
	Loss    int           // percent of packets dropped (0-100)
	Dup     int           // percent of packets duplicated (0-100)
	Reorder int           // percent of packets sent ahead of the queue (needs Delay)
	Rate    int           // rate limit in kbit/s; 0 is unlimited
}

// String formats im as its tc netem arguments, or "none" for the zero value.
func (im Impairment) String() string {
	if im == (Impairment{}) {
		return "none"
	}
	return strings.Join(im.args(), " ")
}

func (im Impairment) args() []string {
	var a []string
	if im.Delay > 0 {
		a = append(a, "delay", fmt.Sprintf("%dms", im.Delay.Milliseconds()))
	}
	if im.Loss > 0 {
		a = append(a, "loss", fmt.Sprintf("%d%%", im.Loss))
	}
	if im.Dup > 0 {
		a = append(a, "duplicate", fmt.Sprintf("%d%%", im.Dup))
	}
	if im.Reorder > 0 {
		a = append(a, "reorder", fmt.Sprintf("%d%%", im.Reorder))
	}
	if im.Rate > 0 {
		a = append(a, "rate", fmt.Sprintf("%dkbit", im.Rate))
	}
	return a
}

// A Link is a Linux network device whose root egress qdisc the test owns.
// Use Link only inside an isolated network namespace or container.
type Link struct {
	Dev  string // interface name, e.g. "lo" inside an isolated netns
	Seed uint64 // netem PRNG seed (requires iproute2 6.15+); 0 omits seed
	cur  Impairment
}

// Setup configures Dev to behave like a 1500-byte-MTU link without
// segmentation offload, then installs a clean netem qdisc. Loopback's
// 64 KiB MTU and TSO/GSO turn megabytes into a handful of packets, which
// makes percentage impairments too coarse.
func (l *Link) Setup() error {
	if runtime.GOOS != "linux" {
		return errors.New("netemtest: requires linux")
	}
	if err := run("ip", "link", "set", l.Dev, "mtu", "1500"); err != nil {
		return err
	}
	_ = run("ethtool", "-K", l.Dev, "tso", "off", "gso", "off", "gro", "off") // best effort
	return l.Set(Impairment{})
}

// Set replaces Dev's root qdisc with a fresh netem qdisc configured as im
// and reads it back to verify the active options.
//
// Set deletes and re-adds the qdisc rather than running "tc qdisc replace":
// replace mutates netem in place, keeping queued packets and any option
// omitted from the new command (such as rate or reorder). The queue limit is
// raised to 100000 packets so that a long delay does not silently turn into
// queue-overflow loss.
func (l *Link) Set(im Impairment) error {
	if runtime.GOOS != "linux" {
		return errors.New("netemtest: requires linux")
	}
	_ = exec.Command("tc", "qdisc", "del", "dev", l.Dev, "root").Run() // absent on first use
	args := l.addArgs(im)
	if err := run("tc", args...); err != nil {
		return err
	}
	out, err := exec.Command("tc", "qdisc", "show", "dev", l.Dev).CombinedOutput()
	if err != nil {
		return fmt.Errorf("netemtest: tc qdisc show: %w: %s", err, bytes.TrimSpace(out))
	}
	if err := verifyShow(im, out); err != nil {
		return err
	}
	l.cur = im
	return nil
}

func (l *Link) addArgs(im Impairment) []string {
	args := []string{"qdisc", "add", "dev", l.Dev, "root", "netem", "limit", "100000"}
	if l.Seed != 0 {
		args = append(args, "seed", strconv.FormatUint(l.Seed, 10))
	}
	return append(args, im.args()...)
}

func verifyShow(im Impairment, out []byte) error {
	want := map[string]bool{}
	for _, a := range im.args() {
		want[a] = true
	}
	for _, kw := range []string{"delay", "loss", "duplicate", "reorder", "rate", "corrupt"} {
		if got := bytes.Contains(out, []byte(" "+kw+" ")); got != want[kw] {
			return fmt.Errorf("netemtest: set %v, device shows %q", im, bytes.TrimSpace(out))
		}
	}
	return nil
}

// Clear removes the root qdisc from Dev and resets Current to the zero value.
func (l *Link) Clear() error {
	if runtime.GOOS != "linux" {
		return errors.New("netemtest: requires linux")
	}
	if err := run("tc", "qdisc", "del", "dev", l.Dev, "root"); err != nil {
		return err
	}
	l.cur = Impairment{}
	return nil
}

// Current returns the impairment last applied by Set.
func (l *Link) Current() Impairment { return l.cur }

// Stats returns the qdisc's sent and dropped packet counters since it was
// last replaced by Set.
func (l *Link) Stats() (sent, dropped uint64, err error) {
	if runtime.GOOS != "linux" {
		return 0, 0, errors.New("netemtest: requires linux")
	}
	out, err := exec.Command("tc", "-s", "qdisc", "show", "dev", l.Dev).CombinedOutput()
	if err != nil {
		return 0, 0, fmt.Errorf("netemtest: tc -s qdisc show: %w: %s", err, bytes.TrimSpace(out))
	}
	return parseStats(out)
}

var (
	statsRE   = regexp.MustCompile(`Sent \d+ bytes (\d+) pkt \(dropped (\d+),`)
	versionRE = regexp.MustCompile(`iproute2-(\d+)\.(\d+)`)
)

func parseStats(out []byte) (sent, dropped uint64, err error) {
	m := statsRE.FindSubmatch(out)
	if m == nil {
		return 0, 0, fmt.Errorf("netemtest: tc -s qdisc show: no counters in %q", bytes.TrimSpace(out))
	}
	sent, err = strconv.ParseUint(string(m[1]), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("netemtest: parse sent: %w", err)
	}
	dropped, err = strconv.ParseUint(string(m[2]), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("netemtest: parse dropped: %w", err)
	}
	return sent, dropped, nil
}

func parseIproute2Version(out []byte) (major, minor int, ok bool) {
	m := versionRE.FindSubmatch(out)
	if m == nil {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(string(m[1]))
	minor, err2 := strconv.Atoi(string(m[2]))
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// Available reports why netemtest cannot run against dev in the current
// environment, or nil if Linux, tc (iproute2 6.15+ for netem seed), and
// CAP_NET_ADMIN are available.
//
// Call Available only against a device in an isolated network namespace.
func Available(dev string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("netemtest: requires linux (got %s)", runtime.GOOS)
	}
	if _, err := exec.LookPath("tc"); err != nil {
		return fmt.Errorf("netemtest: tc not found: %w", err)
	}
	verOut, err := exec.Command("tc", "-V").CombinedOutput()
	if err != nil {
		return fmt.Errorf("netemtest: tc -V: %w: %s", err, bytes.TrimSpace(verOut))
	}
	if maj, min, ok := parseIproute2Version(verOut); ok {
		if maj < 6 || (maj == 6 && min < 15) {
			return fmt.Errorf("netemtest: tc requires iproute2 6.15+ for netem seed (got %d.%d)", maj, min)
		}
	}
	l := &Link{Dev: dev, Seed: 1}
	if err := l.Set(Impairment{}); err != nil {
		return err
	}
	return l.Clear()
}

func run(name string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("netemtest: %s %s: %w: %s", name, strings.Join(args, " "), err, bytes.TrimSpace(stderr.Bytes()))
	}
	return nil
}

// Menu is a default list of single-kind impairments for [Op], so a shrunk
// failure names one impairment at one magnitude. Index 0 is the zero
// [Impairment], so a tape that shrinks toward zero shrinks toward an
// unimpaired link.
var Menu = []Impairment{
	{},
	{Delay: 50 * time.Millisecond},
	{Delay: 200 * time.Millisecond},
	{Delay: 1000 * time.Millisecond},
	{Loss: 10},
	{Loss: 50},
	{Loss: 100},
	{Dup: 50},
	{Delay: 20 * time.Millisecond, Reorder: 50},
	{Rate: 64},
}

// Op returns a fuzztape op that sets the [Link] selected by get to an
// impairment drawn from menu. It panics if menu is empty.
func Op[S any](name string, get func(S) *Link, menu []Impairment) fuzztape.Op[S] {
	if len(menu) == 0 {
		panic("netemtest: Op with empty menu")
	}
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			im := menu[t.IntN(len(menu))]
			t.RecordArgs(im.String())
			if err := get(s).Set(im); err != nil {
				t.Fatalf("netemtest: %v", err)
			}
		},
	}
}
