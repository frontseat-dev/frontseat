package services

import (
	"io"
	"os"
	"testing"

	"github.com/frontseat-dev/frontseat/common/confine"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func programFixture() *runnerv1.RunnerSandbox {
	p := fixture()
	r := p.Services[0]
	r.Entity = "component:default/app"
	r.Program = &runnerv1.RunnerProgram{Root: ".frontseat/runtime/app", Directory: "web", Image: r.Service.Image, Platform: map[string]string{"container-image": "docker://" + r.Service.Image}, Arguments: []string{"./serve"}}
	r.Service.Image = ""
	r.Service.Arguments = nil
	const api = "api:default/web"
	r.Service.Apis = map[string]*typev1.ServiceApi{api: {Port: "http", Exports: map[string]string{"URL": "http://{host}:{port.http}"}}}
	p.Routes[0].Api = api
	return p
}

func TestProgramRequiresItsOwnRootImageAndAPI(t *testing.T) {
	p := programFixture()
	if err := validate(p); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*runnerv1.RunnerSandbox){
		func(d *runnerv1.RunnerSandbox) { d.Services[0].Program.Root = ".frontseat/runtime/other" },
		func(d *runnerv1.RunnerSandbox) { d.Services[0].Program.Directory = "../other" },
		func(d *runnerv1.RunnerSandbox) { d.Services[0].Program.Image = "busybox:latest" },
		func(d *runnerv1.RunnerSandbox) { d.Services[0].Service.Environment = map[string]string{"PATH": "/tmp"} },
		func(d *runnerv1.RunnerSandbox) { d.Routes[0].Api = "api:default/other" },
	} {
		d := programFixture()
		change(d)
		if validate(d) == nil {
			t.Errorf("accepted %s", d)
		}
	}
}

func TestPreparedServiceRunsInItsOwnContainer(t *testing.T) {
	if os.Getenv("TEST_CONTAINER_BRIDGE") == "" {
		t.Skip("needs a Linux bridge and local engine")
	}
	t.Chdir(t.TempDir())
	p := programFixture()
	root := p.Services[0].Program.Root
	for _, dir := range []string{"web", ".frontseat", "home", "tmp"} {
		if err := os.MkdirAll(root+"/"+dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(root+"/"+confine.ActionFile, setup, 0644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(root+"/web/serve", []byte("#!/bin/sh\nset -e\necho hello > \"$HOME/index.html\"\nexec /bin/busybox httpd -f -p 7000 -h \"$HOME\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	runFixture(t, p)
}

func TestTwoAPIsSharingAnEndpointUseOneListener(t *testing.T) {
	d := programFixture()
	const api = "api:default/second"
	s := d.Services[0]
	s.Service.Apis[api] = s.Service.Apis[d.Routes[0].Api]
	d.Routes = append(d.Routes, &runnerv1.RunnerRoute{Service: s.Name, Port: "http", LocalPort: 7000, Api: api})
	if err := validate(d); err != nil {
		t.Fatal(err)
	}
	if len(d.Routes) != 1 {
		t.Fatal("duplicate listener")
	}
}

func TestServiceLinksStayInsideTheirOwnRoot(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Symlink(".", dir+"/a"); err != nil {
		t.Fatal(err)
	}
	if err := writeProgram(io.Discard, root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a/../other", dir+"/b"); err != nil {
		t.Fatal(err)
	}
	if err := writeProgram(io.Discard, root); err == nil {
		t.Fatal("link escaped")
	}
}

func TestOnlyTheGrantedServiceSocketIsMounted(t *testing.T) {
	if os.Getenv("TEST_CONTAINER_BRIDGE") == "" {
		t.Skip("needs local engine")
	}
	d := fixture()
	provider := fixture().Services[0]
	provider.Name = "provider"
	provider.Entity = "resource:default/provider"
	provider.Service.Ports["admin"] = 7001
	provider.Service.Ports["web"] = 7000
	consumer := d.Services[0]
	consumer.Routes = []*runnerv1.RunnerRoute{{Service: "provider", Port: "http", LocalPort: 7800}}
	consumer.Service.Arguments = []string{"sh", "-ec", "test $(find /frontseat -type s | wc -l) -eq 2; wget -qO /tmp/index.html http://127.0.0.1:7800; exec httpd -f -p 7000 -h /tmp"}
	d.Services = []*runnerv1.RunnerService{provider, consumer}
	runFixture(t, d)
}

func TestAMacServiceBinaryMustBeBuiltForLinux(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, tc := range []struct {
		data string
		fail bool
	}{{"#!/bin/sh", false}, {"\x7fELF", false}, {"\xcf\xfa\xed\xfe", true}} {
		if err := root.WriteFile("serve", []byte(tc.data), 0755); err != nil {
			t.Fatal(err)
		}
		if err := checkExecutable(root, &runnerv1.RunnerProgram{Directory: ".", Arguments: []string{"./serve"}}, confine.Action{}); (err != nil) != tc.fail {
			t.Fatalf("program %q: %v", tc.data, err)
		}
	}
}
