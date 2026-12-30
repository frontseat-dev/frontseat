package services

import (
	"fmt"
	"strings"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

const mostServices = 32

func validate(d *runnerv1.RunnerSandbox) error {
	if len(d.GetServices()) == 0 {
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
		if err != nil || ref.String() != s.GetEntity() || ref.Kind != "resource" || entities[s.GetEntity()] {
			return fmt.Errorf("a service has no unique canonical Resource identity")
		}
		entities[s.GetEntity()] = true
		if s.Program != nil {
			return fmt.Errorf("local container runner requires image Resources")
		}
		if err = testservice.Check(s.GetService()); err != nil {
			return fmt.Errorf("service %s: %w", s.Name, err)
		}
		for _, path := range s.Service.Writable {
			if path == "/frontseat" || strings.HasPrefix(path, "/frontseat/") {
				return fmt.Errorf("service mount overlaps the runner")
			}
		}
		if s.GetService().GetTimeout().AsDuration() <= 0 || len(s.GetService().GetExports()) > 0 {
			return fmt.Errorf("a service has a readiness deadline and exports nothing here")
		}
		if len(s.GetService().GetApis()) != 0 {
			return fmt.Errorf("a Resource binds no API")
		}
		if err := checkRoutes(s.GetRoutes(), before, s.GetService().GetPorts()); err != nil {
			return fmt.Errorf("service %s: %w", s.GetName(), err)
		}
		before[s.GetName()] = s
	}
	if err := checkRoutes(d.GetRoutes(), before, nil); err != nil {
		return err
	}
	return nil
}

func checkRoutes(routes []*runnerv1.RunnerRoute, before map[string]*runnerv1.RunnerService, own map[string]int32) error {
	if len(routes)+len(own) > 128 {
		return fmt.Errorf("too many direct service routes")
	}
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
		if route.Api != "" {
			return fmt.Errorf("a Resource route names no API")
		}
	}
	return nil
}
