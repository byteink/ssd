package remote

import (
	"context"
	"fmt"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/byteink/ssd/config"
)

// --no-deps and the rollout override stop Compose from enforcing conditions.
func (c *Client) checkConditions(ctx context.Context) error {
	for _, dep := range c.cfg.DependsOn {
		if dep.Condition == "" || dep.Condition == "service_started" {
			continue
		}
		if err := c.CheckCondition(ctx, dep); err != nil {
			return err
		}
	}
	return nil
}

// CheckCondition observes existing containers without starting dependencies.
// A missing healthcheck or an omitted exit code cannot establish success.
func (c *Client) CheckCondition(ctx context.Context, dep config.Dependency) error {
	cmd := fmt.Sprintf("cd %s && docker compose ps --all --format json %s",
		shellescape.Quote(c.cfg.StackPath()), shellescape.Quote(dep.Name))
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for range 120 {
		out, err := c.SSH(ctx, cmd)
		if err != nil {
			return fmt.Errorf("checking %s for %s: %w", dep.Condition, dep.Name, err)
		}
		rows, err := decodeComposePS(strings.TrimSpace(out))
		if err != nil {
			return err
		}
		pending, err := conditionPending(rows, dep)
		if err != nil || !pending {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s on %s: %w", dep.Condition, dep.Name, ctx.Err())
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("timeout waiting for %s on %s", dep.Condition, dep.Name)
}

func conditionPending(rows []composePS, dep config.Dependency) (bool, error) {
	if len(rows) == 0 {
		return false, fmt.Errorf("missing dependency %s for %s", dep.Name, dep.Condition)
	}
	pending := false
	for _, row := range rows {
		if row.Service != dep.Name {
			return false, fmt.Errorf("unexpected Compose status for %s", dep.Name)
		}
		if dep.Condition == "service_healthy" && row.State == "running" && row.Health == "starting" {
			pending = true
			continue
		}
		if !row.satisfies(dep.Condition) {
			return false, fmt.Errorf("dependency %s does not satisfy %s", dep.Name, dep.Condition)
		}
	}
	return pending, nil
}

func (row composePS) satisfies(condition string) bool {
	switch condition {
	case "service_healthy":
		return row.State == "running" && row.Health == "healthy"
	case "service_completed_successfully":
		return row.State == "exited" && row.ExitCode != nil && *row.ExitCode == 0
	}
	return false
}
