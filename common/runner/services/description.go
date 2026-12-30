package services

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/image"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

const mostServices = 32

func validate(d *runnerv1.RunnerSandbox) error {
	if len(d.GetServices()) == 0 && d.GetApplication() == nil {
		return fmt.Errorf("missing container services")
	}
	if len(d.GetServices()) > mostServices {
		return fmt.Errorf("an action may start at most %d services", mostServices)
	}
	before := map[string]*runnerv1.RunnerService{}
	entities := map[string]bool{}
	for _, s := range d.GetServices() {
		if !testservice.Named(s.GetName()) || before[s.GetName()] != nil {
			return fmt.Errorf("a service has no unique plain name")
		}
		ref, err := entity.Parse(s.GetEntity())
		if err != nil || ref.String() != s.GetEntity() || (ref.Kind != "resource" && ref.Kind != "component") || entities[s.GetEntity()] {
			return fmt.Errorf("a service has no unique canonical service identity")
		}
		entities[s.GetEntity()] = true
		if p := s.Program; p != nil {
			if err = testservice.Program(s.Service); err != nil {
				return err
			}
			if p.Root != testservice.RuntimeDirectory+"/"+s.Name || !fs.ValidPath(p.Directory) || strings.Contains(p.Directory, "\\") || len(p.Arguments) == 0 || p.Arguments[0] == "" || len(s.Service.Environment) != 0 {
				return fmt.Errorf("invalid prepared program for %s", s.Name)
			}
			if _, e := image.Read(p.Image); e != nil || strings.TrimPrefix(p.Platform["container-image"], "docker://") != p.Image {
				return fmt.Errorf("program %s requires its pinned preparation image", s.Name)
			}
		} else if ref.Kind != "resource" {
			return fmt.Errorf("a Component starts a prepared program")
		} else if err = testservice.Check(s.GetService()); err != nil {
			return fmt.Errorf("service %s: %w", s.Name, err)
		}
		for _, path := range s.Service.Writable {
			if s.Program != nil && (path == "/runtime" || strings.HasPrefix(path, "/runtime/")) || path == "/frontseat" || strings.HasPrefix(path, "/frontseat/") {
				return fmt.Errorf("service mount overlaps the runner")
			}
		}
		if s.GetService().GetTimeout().AsDuration() <= 0 || len(s.GetService().GetExports()) > 0 {
			return fmt.Errorf("a service has a readiness deadline and exports nothing here")
		}
		if ref.Kind == "resource" && len(s.GetService().GetApis()) != 0 {
			return fmt.Errorf("a Resource binds no API")
		}
		if err := checkRoutes(s.GetRoutes(), before, s.GetService().GetPorts()); err != nil {
			return fmt.Errorf("service %s: %w", s.GetName(), err)
		}
		s.Routes = listeners(s.Routes)
		if setup := s.Setup; setup != nil {
			declared := testservice.Setup{Image: setup.Image, Ports: setup.Ports, Command: setup.Command, Arguments: setup.Arguments, TimeoutSeconds: setup.TimeoutSeconds}
			if err := declared.Check(s.Service); err != nil {
				return fmt.Errorf("service %s setup: %w", s.Name, err)
			}
		}
		if err := validatePolicies(s); err != nil {
			return err
		}
		before[s.GetName()] = s
	}
	if err := checkRoutes(d.GetRoutes(), before, d.GetApplication().GetService().GetPorts()); err != nil {
		return err
	}
	if app := d.Application; app != nil {
		if app.Setup != nil {
			return fmt.Errorf("setup belongs to a supporting service")
		}
		p := app.Program
		ref, err := entity.Parse(app.Entity)
		if err != nil || ref.Kind != "component" || ref.String() != app.Entity || app.Name != "application" || before[app.Name] != nil || len(app.Routes) > 0 {
			return fmt.Errorf("invalid native test application identity or routes")
		}
		if p == nil || p.Root != testservice.RuntimeDirectory+"/application" ||
			p.Image != "" || p.Platform["container-image"] != "" ||
			!fs.ValidPath(p.Directory) || strings.Contains(p.Directory, "\\") ||
			len(p.Arguments) == 0 || p.Arguments[0] == "" {
			return fmt.Errorf("invalid native test application")
		}
		if err := testservice.Application(app.Service); err != nil {
			return err
		}
		if err := validatePolicies(app); err != nil {
			return err
		}
		if app.Service.GetTimeout().AsDuration() <= 0 || len(app.Service.Environment) > 0 || len(app.Service.Writable) > 0 || app.Service.User != "" || len(app.Service.Apis) > 0 || len(app.Service.Exports) > 0 {
			return fmt.Errorf("invalid application settings")
		}

	}
	d.Routes = listeners(d.Routes)
	return nil
}

// Each API grant has already been checked. APIs of one endpoint share
// its listener and socket mount.
func listeners(routes []*runnerv1.RunnerRoute) []*runnerv1.RunnerRoute {
	slices.SortFunc(routes, func(a, b *runnerv1.RunnerRoute) int { return int(a.LocalPort - b.LocalPort) })
	return slices.CompactFunc(routes, func(a, b *runnerv1.RunnerRoute) bool { return a.LocalPort == b.LocalPort })
}

func checkRoutes(routes []*runnerv1.RunnerRoute, before map[string]*runnerv1.RunnerService, own map[string]int32) error {
	ports := map[int32]string{}
	for _, port := range own {
		ports[port] = "listening"
	}
	seen := map[string]bool{}
	for _, route := range routes {
		provider := before[route.GetService()]
		if provider == nil || provider.GetService().GetPorts()[route.GetPort()] == 0 {
			return fmt.Errorf("a route names no earlier provider endpoint")
		}
		endpoint := route.Service + "/" + route.Port
		if route.LocalPort < 1 || route.LocalPort > 65535 || (ports[route.LocalPort] != "" && ports[route.LocalPort] != endpoint) {
			return fmt.Errorf("a route has no distinct local endpoint")
		}
		key := endpoint + "/" + route.Api
		if seen[key] {
			return fmt.Errorf("a route is repeated")
		}
		seen[key], ports[route.LocalPort] = true, endpoint
		ref, _ := entity.Parse(provider.Entity)
		if ref.Kind == "component" {
			if provider.Service.Apis[route.Api].GetPort() != route.Port {
				return fmt.Errorf("route grants a port outside its API")
			}
		} else if route.Api != "" {
			return fmt.Errorf("a Resource route names no API")
		}
	}
	if len(ports) > 128 {
		return fmt.Errorf("too many direct service routes")
	}
	return nil
}
