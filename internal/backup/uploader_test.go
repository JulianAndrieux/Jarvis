package backup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseCommand(t *testing.T) {
	got, err := ParseCommand(`rclone copyto {file} "remote:jarvis backups/{name}"`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rclone", "copyto", "{file}", "remote:jarvis backups/{name}"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	got, err = ParseCommand(`  scp  '{file}'   host:'/dir with space/'  `)
	if err != nil || !reflect.DeepEqual(got, []string{"scp", "{file}", "host:/dir with space/"}) {
		t.Errorf("guillemets simples : %q, %v", got, err)
	}
	if got, err := ParseCommand("   "); err != nil || got != nil {
		t.Errorf("vide : %q, %v", got, err)
	}
	if _, err := ParseCommand(`rclone copyto "{file} remote:`); err == nil {
		t.Error("guillemet non fermé accepté")
	}
	if _, err := ParseCommand(`rclone copyto /etc/passwd remote:`); err == nil {
		t.Error("commande sans {file} acceptée")
	}
}

// Le faux binaire : le binaire de test lui-même, qui écrit ses arguments.
func TestHelperUploader(t *testing.T) {
	out := os.Getenv("JARVIS_FAKE_UPLOADER_OUT")
	if out == "" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) > 0 && args[0] == "sleep" {
		time.Sleep(time.Minute)
	}
	if len(args) > 0 && args[0] == "fail" {
		os.Stderr.WriteString("quota dépassé")
		os.Exit(3)
	}
	os.WriteFile(out, []byte(strings.Join(args, "\n")), 0o600)
	os.Exit(0)
}

func fakeUploader(t *testing.T, args ...string) (CommandUploader, string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "args.txt")
	t.Setenv("JARVIS_FAKE_UPLOADER_OUT", out)
	return CommandUploader{Args: append([]string{os.Args[0], "-test.run=TestHelperUploader", "--"}, args...)}, out
}

func TestCommandUploader_SubstitutesAndRunsWithoutShell(t *testing.T) {
	u, out := fakeUploader(t, "copyto", "{file}", "remote:jarvis/{name}")
	path := filepath.Join(t.TempDir(), "jarvis-2026;rm -rf ~.archive.gz")
	if err := u.Upload(context.Background(), path); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(string(b), "\n")
	want := []string{"copyto", path, "remote:jarvis/" + filepath.Base(path)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("arguments reçus %q, want %q", got, want)
	}
}

func TestCommandUploader_ErrorIncludesOutput(t *testing.T) {
	u, _ := fakeUploader(t, "fail", "{file}")
	err := u.Upload(context.Background(), "/tmp/x.archive.gz")
	if err == nil || !strings.Contains(err.Error(), "quota dépassé") {
		t.Errorf("err = %v", err)
	}
}

func TestCommandUploader_Timeout(t *testing.T) {
	u, _ := fakeUploader(t, "sleep", "{file}")
	u.Timeout = 300 * time.Millisecond
	start := time.Now()
	err := u.Upload(context.Background(), "/tmp/x.archive.gz")
	if err == nil {
		t.Fatal("pas d'erreur au délai")
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("délai non respecté : %v", time.Since(start))
	}
}
