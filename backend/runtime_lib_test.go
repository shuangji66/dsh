package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedLibatomicAvailable(t *testing.T) {
	if !nodeRuntimeSupported() {
		t.Skip("当前平台不支持托管 Node.js")
	}
	data, err := embeddedLibatomicFor()
	if err != nil {
		t.Fatalf("embeddedLibatomicFor: %v", err)
	}
	if len(data) < 1024 || !bytes.HasPrefix(data, []byte("\x7fELF")) {
		t.Fatalf("内嵌 libatomic 不是有效的 ELF（长度 %d）", len(data))
	}
}

func TestEnsureManagedRuntimeLibsWritesAndRepairs(t *testing.T) {
	if !nodeRuntimeSupported() {
		t.Skip("当前平台不支持托管 Node.js")
	}
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	want, err := embeddedLibatomicFor()
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureManagedRuntimeLibs(renv); err != nil {
		t.Fatalf("ensureManagedRuntimeLibs: %v", err)
	}
	dst := filepath.Join(runtimeLibDirFor(renv), libatomicFileName)
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("读取释放的 libatomic 失败: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("释放的 libatomic 内容与内嵌不一致")
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm()&0o444 == 0 {
		t.Fatalf("释放的 libatomic 权限异常: %v %v", fi, err)
	}
	// 损坏/被截断的文件应在下次启动时被修复。
	if err := os.WriteFile(dst, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureManagedRuntimeLibs(renv); err != nil {
		t.Fatalf("ensureManagedRuntimeLibs (repair): %v", err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, want) {
		t.Fatal("损坏的 libatomic 未被修复")
	}
}

func TestManagedLibPathPrependsWithoutDuplicates(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	dir := runtimeLibDirFor(renv)
	if got, want := managedLibPathFor(renv, "/opt/lib:"+dir+":/usr/lib"), dir+":/opt/lib:/usr/lib"; got != want {
		t.Fatalf("managedLibPathFor = %q, want %q", got, want)
	}
	env := withManagedLibEnv([]string{"LD_LIBRARY_PATH=/x", "PATH=/bin"}, renv)
	if got, want := envLookupFirst(env, "LD_LIBRARY_PATH"), dir+":/x"; got != want {
		t.Fatalf("withManagedLibEnv LD_LIBRARY_PATH = %q, want %q", got, want)
	}
}

func TestMissingSharedLibraryName(t *testing.T) {
	out := "node: error while loading shared libraries: libatomic.so.1: cannot open shared object file: No such file or directory"
	if got := missingSharedLibraryName(out); got != "libatomic.so.1" {
		t.Fatalf("missingSharedLibraryName = %q, want libatomic.so.1", got)
	}
	if got := missingSharedLibraryName("v26.15.1"); got != "" {
		t.Fatalf("正常输出不应匹配缺失库，实得 %q", got)
	}
}

// fakeNodeArchiveWithScript 生成带自定义 bin/node 脚本的归档，用于验证自检环境。
func fakeNodeArchiveWithScript(t *testing.T, version, nodeScript string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	top := fmt.Sprintf("node-v%s-linux-x64", version)
	addDir := func(name string) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	addFile := func(name, body string, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	addDir(top + "/")
	addDir(top + "/bin/")
	addDir(top + "/lib/")
	addDir(top + "/lib/node_modules/")
	addDir(top + "/lib/node_modules/npm/")
	addDir(top + "/lib/node_modules/npm/bin/")
	addFile(top+"/bin/node", nodeScript, 0o755)
	addFile(top+"/bin/npm", "#!/bin/sh\nexit 0\n", 0o755)
	addFile(top+"/lib/node_modules/npm/bin/npm-cli.js", "// fake npm-cli.js\n", 0o644)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNodeInstallSelfCheckGetsBundledLibEnv(t *testing.T) {
	if !nodeRuntimeSupported() {
		t.Skip("当前平台不支持托管 Node.js")
	}
	m, renv, dataDir := setupNodeRuntimeTest(t)
	libDir := runtimeLibDirFor(renv)
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  --version)\n" +
		"    case \"$LD_LIBRARY_PATH\" in\n" +
		"      \"" + libDir + "\"*) ;;\n" +
		"      *) echo \"LD_LIBRARY_PATH missing " + libDir + ": $LD_LIBRARY_PATH\" >&2; exit 1 ;;\n" +
		"    esac\n" +
		"    if [ ! -f \"" + filepath.Join(libDir, libatomicFileName) + "\" ]; then echo 'bundled libatomic missing' >&2; exit 1; fi\n" +
		"    echo v26.15.1; exit 0 ;;\n" +
		"  *npm-cli.js) echo 11.21.3; exit 0 ;;\n" +
		"esac\n" +
		"exit 1\n"
	archive := fakeNodeArchiveWithScript(t, "26.15.1", script)
	sum := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arch, _ := nodeArchName()
		switch {
		case r.URL.Path == "/index.json":
			json.NewEncoder(w).Encode([]map[string]any{{"version": "v26.15.1", "files": []string{"linux-" + arch}}})
		case strings.HasSuffix(r.URL.Path, "SHASUMS256.txt"):
			fmt.Fprintf(w, "%s  node-v26.15.1-linux-%s.tar.gz\n", hex.EncodeToString(sum[:]), arch)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prevBase := nodeMirrorBase
	nodeMirrorBase = srv.URL
	t.Cleanup(func() { nodeMirrorBase = prevBase })

	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	job := waitNodeJob(t, m)
	if job.Phase != "done" || job.Error != "" {
		t.Fatalf("自检应带上托管运行时库目录并成功: %+v", job)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "runtime", "lib", libatomicFileName)); err != nil {
		t.Fatalf("安装流程应释放 libatomic: %v", err)
	}
}

func TestNodeInstallReportsMissingSharedLibrary(t *testing.T) {
	if !nodeRuntimeSupported() {
		t.Skip("当前平台不支持托管 Node.js")
	}
	m, _, _ := setupNodeRuntimeTest(t)
	script := "#!/bin/sh\necho 'node: error while loading shared libraries: libatomic.so.1: cannot open shared object file: No such file or directory' >&2\nexit 1\n"
	archive := fakeNodeArchiveWithScript(t, "26.15.1", script)
	sum := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arch, _ := nodeArchName()
		switch {
		case r.URL.Path == "/index.json":
			json.NewEncoder(w).Encode([]map[string]any{{"version": "v26.15.1", "files": []string{"linux-" + arch}}})
		case strings.HasSuffix(r.URL.Path, "SHASUMS256.txt"):
			fmt.Fprintf(w, "%s  node-v26.15.1-linux-%s.tar.gz\n", hex.EncodeToString(sum[:]), arch)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prevBase := nodeMirrorBase
	nodeMirrorBase = srv.URL
	t.Cleanup(func() { nodeMirrorBase = prevBase })

	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	job := waitNodeJob(t, m)
	if job.Phase != "error" || job.ErrorRef == nil || job.ErrorRef.Code != "err_node_missing_system_lib" {
		t.Fatalf("缺系统库应返回明确错误码: %+v", job)
	}
	if job.ErrorRef.Params["lib"] != "libatomic.so.1" {
		t.Fatalf("错误参数应带缺失库名: %+v", job.ErrorRef.Params)
	}
}
