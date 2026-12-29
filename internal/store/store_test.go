package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Emrebener/brig/internal/spec"
)

var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

const hostKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nc2VjcmV0\n-----END OPENSSH PRIVATE KEY-----\n"

// owners notes what a store gives to whom, since only root could really do it.
type owners struct {
	mu sync.Mutex
	of map[string]string // by the end of the path
}

func (o *owners) chown(path string, uid, gid int) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	o.of[path[strings.LastIndex(path, "/vms/")+1:]] = fmt.Sprintf("%d:%d", uid, gid)
	return nil
}

func newStore(t *testing.T) (Store, *owners) {
	t.Helper()
	o := &owners{of: map[string]string{}}
	s := Store{Root: t.TempDir(), Chown: o.chown}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s, o
}

func install(t *testing.T, s Store, k Kind, text string, at time.Time) string {
	t.Helper()
	sum := sha256.Sum256([]byte(text))
	sha := hex.EncodeToString(sum[:])
	if err := s.Install(k, sha, strings.NewReader(text), at); err != nil {
		t.Fatal(err)
	}
	return sha
}

// ready is a store in which VMs can be made.
func ready(t *testing.T) (Store, *owners) {
	t.Helper()
	s, o := newStore(t)
	install(t, s, Image, "image", now)
	install(t, s, Kernel, "kernel", now)
	return s, o
}

func want(name string) spec.Create {
	return spec.Create{
		Name: name, VCPUs: 4, MemoryMiB: 2048, DiskMiB: 20480, IdleMinutes: 15, DNS: "9.9.9.9",
		AuthorizedKey: "ssh-ed25519 KEY", HostKey: hostKey,
	}
}

func create(t *testing.T, s Store, name string) spec.VM {
	t.Helper()
	vm, err := s.Create(context.Background(), want(name), now)
	if err != nil {
		t.Fatal(err)
	}
	return vm
}

// files lists everything in the store, for tests that nothing is left behind.
func files(t *testing.T, s Store) (list []string) {
	t.Helper()
	err := filepath.WalkDir(s.Root, func(path string, d os.DirEntry, err error) error {
		if !d.IsDir() {
			rel, _ := filepath.Rel(s.Root, path)
			list = append(list, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestAnInstalledFileIsWhatItSaysItIs(t *testing.T) {
	s, _ := newStore(t)
	before := files(t, s)
	wrong := strings.Repeat("0", 64)
	if err := s.Install(Image, wrong, strings.NewReader("x"), now); err == nil {
		t.Error("a file with another checksum is installed")
	}
	for _, sha := range []string{"", "abc", strings.Repeat("Z", 64), "../" + wrong[:61], strings.ToUpper(strings.Repeat("a", 64))} {
		if err := s.Install(Image, sha, strings.NewReader("x"), now); err == nil {
			t.Errorf("the checksum %q is taken", sha)
		}
	}
	if err := s.Install("disk", wrong, strings.NewReader("x"), now); err == nil {
		t.Error("an unknown kind is installed")
	}
	if after := files(t, s); !slices.Equal(before, after) {
		t.Errorf("left behind: %v", after)
	}

	sha := install(t, s, Image, "image", now)
	path, err := s.Path(Image, sha)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	info, _ := os.Stat(path)
	if err != nil || string(data) != "image" || info.Mode().Perm() != 0o444 {
		t.Errorf("%q, %v, %v", data, err, info.Mode())
	}
}

func TestTheNewestIsTheLastOneInstalled(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.Newest(Image); !errors.Is(err, ErrNotBuilt) {
		t.Errorf("without an image: %v", err)
	}
	a := install(t, s, Image, "a", now)
	b := install(t, s, Image, "b", now.Add(time.Hour))
	if got, _ := s.Newest(Image); got != b {
		t.Error("the newest is not the last one")
	}
	install(t, s, Image, "a", now.Add(2*time.Hour))
	if got, _ := s.Newest(Image); got != a {
		t.Error("installing an old one again does not make it the newest")
	}
}

func TestANewVMHasARecordAndASeededDisk(t *testing.T) {
	s, o := ready(t)
	vm := create(t, s, "sketchy-repo")
	image, _ := s.Newest(Image)
	kernel, _ := s.Newest(Kernel)
	if vm.UID != FirstUID || vm.Image != image || vm.Kernel != kernel || !vm.Created.Equal(now) || vm.HostKey != "" {
		t.Errorf("%+v", vm)
	}
	got, err := s.Get("sketchy-repo")
	if err != nil {
		t.Fatal(err)
	}
	if got.DiskUsed == 0 || got.DiskUsed > 50e6 {
		t.Errorf("an empty disk takes %d bytes", got.DiskUsed)
	}
	got.DiskUsed = 0
	if got != vm {
		t.Errorf("read back %+v, want %+v", got, vm)
	}

	dir := filepath.Join(s.Root, "vms", "sketchy-repo")
	record, _ := os.ReadFile(filepath.Join(dir, "vm.json"))
	if strings.Contains(string(record), "PRIVATE") {
		t.Error("the guest's private key is in its record")
	}
	disk := filepath.Join(dir, "disk.ext4")
	if info, err := os.Stat(disk); err != nil || info.Size() != 20<<30 || info.Mode().Perm() != 0o600 {
		t.Errorf("the disk: %v, %v", info, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("more than the record and the disk: %v", entries)
	}

	look := func(command string) string {
		out, err := exec.Command("debugfs", "-R", command, disk).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for path, text := range map[string]string{
		"/upper/etc/hostname":                  "sketchy-repo\n",
		"/upper/etc/hosts":                     "127.0.0.1 localhost sketchy-repo\n",
		"/upper/etc/resolv.conf":               "nameserver 9.9.9.9\n",
		"/upper/etc/ssh/ssh_host_ed25519_key":  hostKey,
		"/upper/home/dev/.ssh/authorized_keys": "ssh-ed25519 KEY\n",
	} {
		if got := look("cat " + path); got != text {
			t.Errorf("%s holds %q, want %q", path, got, text)
		}
	}
	if id := look("cat /upper/etc/machine-id"); !regexp.MustCompile(`\A[0-9a-f]{32}\n\z`).MatchString(id) {
		t.Errorf("the machine ID is %q", id)
	}
	for path, mode := range map[string]string{
		"/upper": "0755", "/upper/etc": "0755", "/upper/etc/ssh": "0755", "/upper/etc/ssh/ssh_host_ed25519_key": "0600",
		"/upper/home": "0755", "/upper/home/dev": "0700", "/upper/home/dev/.ssh": "0700", "/upper/home/dev/.ssh/authorized_keys": "0600",
		"/work": "0755",
	} {
		if got := look("stat " + path); !regexp.MustCompile(`Mode:\s+` + mode).MatchString(got) {
			t.Errorf("%s does not have mode %s:\n%s", path, mode, got)
		}
	}

	seed := "vms/.new-sketchy-repo/seed/upper/"
	for path, owner := range map[string]string{
		seed + "home/dev": "1000:1000", seed + "home/dev/.ssh": "1000:1000", seed + "home/dev/.ssh/authorized_keys": "1000:1000",
		"vms/.new-sketchy-repo/disk.ext4": "870000:870000",
	} {
		if o.of[path] != owner {
			t.Errorf("%s belongs to %q, want %s", path, o.of[path], owner)
		}
	}
	if len(o.of) != 4 {
		t.Errorf("something else changed hands: %v", o.of)
	}
}

func TestTwoVMsDoNotLookAlike(t *testing.T) {
	s, _ := ready(t)
	ids := map[string]bool{}
	for _, name := range []string{"a", "b"} {
		create(t, s, name)
		out, _ := exec.Command("debugfs", "-R", "cat /upper/etc/machine-id", filepath.Join(s.Root, "vms", name, "disk.ext4")).Output()
		ids[string(out)] = true
	}
	if len(ids) != 2 {
		t.Errorf("machine IDs: %v", ids)
	}
}

func TestEachVMHasAUserOfItsOwn(t *testing.T) {
	s, _ := ready(t)
	for i, name := range []string{"a", "b", "c"} {
		if vm := create(t, s, name); vm.UID != FirstUID+i {
			t.Errorf("%s has the user ID %d", name, vm.UID)
		}
	}
	if err := s.Remove("b", nil); err != nil {
		t.Fatal(err)
	}
	if vm := create(t, s, "d"); vm.UID != FirstUID+1 {
		t.Errorf("the free user ID is not used again: %d", vm.UID)
	}
}

func TestUserIDsRunOut(t *testing.T) {
	s, _ := ready(t)
	for i := range MaxVMs {
		vm := spec.VM{Create: want(fmt.Sprintf("vm%d", i)), UID: FirstUID + i}
		if err := os.MkdirAll(filepath.Join(s.Root, "vms", vm.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.write(vm, vm.Name); err != nil {
			t.Fatal(err)
		}
	}
	if vm, err := s.Create(context.Background(), want("last"), now); err == nil {
		t.Errorf("VM %d gets the user ID %d", MaxVMs+1, vm.UID)
	}
}

func TestVMsMadeAtOnceDoNotShareAUser(t *testing.T) {
	s, _ := ready(t)
	var wg sync.WaitGroup
	ids := make([]int, 10)
	for i := range ids {
		wg.Go(func() {
			vm, err := s.Create(context.Background(), want(fmt.Sprintf("vm%d", i)), now)
			if err != nil {
				t.Error(err)
			}
			ids[i] = vm.UID
		})
	}
	wg.Wait()
	slices.Sort(ids)
	if got := len(slices.Compact(ids)); got != 10 {
		t.Errorf("%d different user IDs: %v", got, ids)
	}
}

func TestANameIsUsedOnce(t *testing.T) {
	s, _ := ready(t)
	create(t, s, "a")
	before := files(t, s)
	if _, err := s.Create(context.Background(), want("a"), now); !errors.Is(err, ErrExists) {
		t.Errorf("a second VM of that name: %v", err)
	}
	if after := files(t, s); !slices.Equal(before, after) {
		t.Errorf("it changed the store: %v", after)
	}
}

func TestAFailedCreateLeavesNothing(t *testing.T) {
	s, _ := ready(t)
	before := files(t, s)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mkfs.ext4"), []byte("#!/bin/sh\necho no room >&2; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if _, err := s.Create(context.Background(), want("a"), now); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Errorf("the error does not say what mkfs said: %v", err)
	}
	if after := files(t, s); !slices.Equal(before, after) {
		t.Errorf("left behind: %v", after)
	}
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Errorf("%v, %v", list, err)
	}
}

func TestWhatACrashLeftBehindIsNoHindrance(t *testing.T) {
	s, _ := ready(t)
	stale := filepath.Join(s.Root, "vms", ".new-a", "seed")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Errorf("a half-made VM is listed: %v, %v", list, err)
	}
	create(t, s, "a")
}

func TestWithoutAnImageNoVM(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.Create(context.Background(), want("a"), now); !errors.Is(err, ErrNotBuilt) || !strings.Contains(err.Error(), "brig build") {
		t.Errorf("%v; want an error that names brig build", err)
	}
}

func TestVMsAreListedByNameAndRemovedWhole(t *testing.T) {
	s, _ := ready(t)
	for _, name := range []string{"c", "a", "b"} {
		create(t, s, name)
	}
	if err := s.Remove("b", nil); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].Name != "a" || list[1].Name != "c" {
		t.Errorf("%v, %v", list, err)
	}
	for _, name := range []string{"b", "nobody"} {
		if err := s.Remove(name, nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("Remove(%q) = %v", name, err)
		}
		if _, err := s.Get(name); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", ".", "..", "../images", "a/../c"} {
		if err := s.Remove(name, nil); err == nil {
			t.Errorf("Remove(%q) passes", name)
		}
	}
}

func TestOldImagesGoWhenNoVMUsesThem(t *testing.T) {
	s, _ := ready(t)
	first, _ := s.Newest(Image)
	create(t, s, "a")
	unused := install(t, s, Image, "unused", now.Add(time.Hour))
	newest := install(t, s, Image, "newest", now.Add(2*time.Hour))
	removed, err := s.Collect()
	if err != nil || !slices.Equal(removed, []string{unused}) {
		t.Errorf("removed %v, %v; want the unused one", removed, err)
	}
	for _, sha := range []string{first, newest} {
		if _, err := s.Path(Image, sha); err != nil {
			t.Errorf("%s: %v", sha[:8], err)
		}
	}
	if err := s.Remove("a", nil); err != nil {
		t.Fatal(err)
	}
	if removed, _ := s.Collect(); !slices.Equal(removed, []string{first}) {
		t.Errorf("after its last VM the first image stays: %v", removed)
	}
	if _, err := s.Newest(Kernel); err != nil {
		t.Errorf("the only kernel is gone: %v", err)
	}
}

func TestWhatWasInterruptedIsCollected(t *testing.T) {
	s, _ := ready(t)
	create(t, s, "a")
	before := files(t, s)
	old, fresh := filepath.Join(s.Root, "image/.new-1"), filepath.Join(s.Root, "image/.new-2")
	for _, path := range []string{old, fresh, filepath.Join(s.Root, "vms/.old-b/disk.ext4"), filepath.Join(s.Root, "vms/.new-c/disk.ext4")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Collect(); err != nil {
		t.Fatal(err)
	}
	// Another install may be writing the fresh one.
	if after := files(t, s); !slices.Equal(after, append([]string{"image/.new-2"}, before...)) {
		t.Errorf("there is %v, and before there was %v", after, before)
	}
}

func TestADamagedRecordDoesNotHideTheOthers(t *testing.T) {
	s, _ := ready(t)
	for _, name := range []string{"a", "b", "c"} {
		create(t, s, name)
	}
	if err := os.WriteFile(filepath.Join(s.Dir("b"), "vm.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 3 || list[0].Damaged || !list[1].Damaged || list[1].Name != "b" || list[2].Damaged {
		t.Fatalf("%+v, %v", list, err)
	}
	if _, err := s.Get("b"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("Get: %v", err)
	}
	// Its disk still says whose it is. Here that is whoever runs the test.
	if list[1].UID != os.Getuid() {
		t.Errorf("its user is %d, and the disk belongs to %d", list[1].UID, os.Getuid())
	}
	if err := s.Remove("b", nil); err != nil {
		t.Errorf("it cannot be removed: %v", err)
	}
}

func TestARecordWithAStrangeUserIsDamaged(t *testing.T) {
	s, _ := ready(t)
	vm := create(t, s, "a")
	for _, uid := range []int{0, 1000, FirstUID - 1, FirstUID + MaxVMs} {
		vm.UID = uid
		if err := s.write(vm, "a"); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Get("a"); err == nil {
			t.Errorf("a VM would run as the user %d", got.UID)
		}
	}
}
