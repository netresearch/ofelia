// Copyright (c) 2025-2026 Netresearch DTT GmbH
// SPDX-License-Identifier: MIT

package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lufox-digital/ofelia/core/domain"
	"github.com/lufox-digital/ofelia/middlewares"
	"github.com/lufox-digital/ofelia/test"
)

func TestMergeJobMaps(t *testing.T) {
	t.Parallel()

	t.Run("left empty right has keys", func(t *testing.T) {
		t.Parallel()
		right := map[string]string{"a": "right"}
		got := mergeJobMaps(nil, right, true)
		assert.Equal(t, right, got)
		got = mergeJobMaps(nil, right, false)
		assert.Equal(t, right, got)
	})

	t.Run("same key useRightIfExists false keeps left", func(t *testing.T) {
		t.Parallel()
		left := map[string]string{"a": "left"}
		right := map[string]string{"a": "right"}
		got := mergeJobMaps(left, right, false)
		assert.Equal(t, "left", got["a"])
	})

	t.Run("same key useRightIfExists true uses right", func(t *testing.T) {
		t.Parallel()
		left := map[string]string{"a": "left"}
		right := map[string]string{"a": "right"}
		got := mergeJobMaps(left, right, true)
		assert.Equal(t, "right", got["a"])
	})

	t.Run("disjoint keys both present", func(t *testing.T) {
		t.Parallel()
		left := map[string]string{"a": "left"}
		right := map[string]string{"b": "right"}
		got := mergeJobMaps(left, right, false)
		assert.Len(t, got, 2)
		assert.Equal(t, "left", got["a"])
		assert.Equal(t, "right", got["b"])
		got = mergeJobMaps(left, right, true)
		assert.Len(t, got, 2)
		assert.Equal(t, "left", got["a"])
		assert.Equal(t, "right", got["b"])
	})

	t.Run("both empty", func(t *testing.T) {
		t.Parallel()
		got := mergeJobMaps(map[string]string{}, map[string]string{}, true)
		assert.NotNil(t, got)
		assert.Empty(t, got)
	})
}

func TestCanRunServiceJob(t *testing.T) {
	t.Parallel()
	logger := test.NewTestLogger()

	t.Run("job-local on non-service returns false", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnServiceContainer(jobLocal, "myjob", "c1", false, logger)
		assert.False(t, got)
	})

	t.Run("job-service-run on non-service returns false", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnServiceContainer(jobServiceRun, "myjob", "c1", false, logger)
		assert.False(t, got)
	})

	t.Run("job-local on service returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnServiceContainer(jobLocal, "myjob", "c1", true, logger)
		assert.True(t, got)
	})

	t.Run("job-exec on non-service returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnServiceContainer(jobExec, "myjob", "c1", false, logger)
		assert.True(t, got)
	})

	t.Run("job-run on non-service returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnStoppedContainer(jobRun, "myjob", "c1", false, logger)
		assert.True(t, got)
	})

	t.Run("job-compose on non-service returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnServiceContainer(jobCompose, "myjob", "c1", false, logger)
		assert.True(t, got)
	})

	t.Run("unknown job type returns false", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnServiceContainer("job-unknown", "myjob", "c1", false, logger)
		assert.False(t, got)
	})
}

func TestCanRunJobInStoppedContainer(t *testing.T) {
	t.Parallel()
	logger := test.NewTestLogger()

	t.Run("job-exec on stopped returns false", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnStoppedContainer(jobExec, "myjob", "c1", false, logger)
		assert.False(t, got)
	})

	t.Run("job-exec on running returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnStoppedContainer(jobExec, "myjob", "c1", true, logger)
		assert.True(t, got)
	})

	t.Run("job-run on stopped returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnStoppedContainer(jobRun, "myjob", "c1", false, logger)
		assert.True(t, got)
	})

	t.Run("job-run on running returns true", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnStoppedContainer(jobRun, "myjob", "c1", true, logger)
		assert.True(t, got)
	})

	t.Run("unknown job type returns false", func(t *testing.T) {
		t.Parallel()
		got := checkJobTypeAllowedOnStoppedContainer("job-unknown", "myjob", "c1", false, logger)
		assert.False(t, got)
	})
}

func TestSplitLabelsWebhookFromServiceContainer(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                       "true",
				"ofelia.service":                       "true",
				"ofelia.webhook.slack-alerts.preset":   "slack",
				"ofelia.webhook.slack-alerts.id":       "T123/B456",
				"ofelia.webhook.slack-alerts.secret":   "xoxb-secret",
				"ofelia.webhook.slack-alerts.trigger":  "error",
				"ofelia.webhook.discord-notify.preset": "discord",
				"ofelia.webhook.discord-notify.url":    "https://discord.example.com/webhook",
			},
		},
	}

	_, _, _, _, _, _, webhookConfigs := c.splitContainersLabelsIntoJobMapsByType(containers)

	require.Len(t, webhookConfigs, 2, "expected 2 webhook configs")

	slack, ok := webhookConfigs["slack-alerts"]
	require.True(t, ok, "slack-alerts webhook not found")
	assert.Equal(t, "slack", slack["preset"])
	assert.Equal(t, "T123/B456", slack["id"])
	assert.Equal(t, "xoxb-secret", slack["secret"])
	assert.Equal(t, "error", slack["trigger"])

	discord, ok := webhookConfigs["discord-notify"]
	require.True(t, ok, "discord-notify webhook not found")
	assert.Equal(t, "discord", discord["preset"])
	assert.Equal(t, "https://discord.example.com/webhook", discord["url"])
}

func TestWebhookLabelsIgnoredOnNonServiceContainer(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "worker-container",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                     "true",
				"ofelia.webhook.slack-alerts.preset": "slack",
				"ofelia.webhook.slack-alerts.id":     "T123/B456",
			},
		},
	}

	_, _, _, _, _, _, webhookConfigs := c.splitContainersLabelsIntoJobMapsByType(containers)

	assert.Empty(t, webhookConfigs, "webhook configs should be empty for non-service container")
}

func TestBuildFromDockerContainersWithWebhooks(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                      "true",
				"ofelia.service":                      "true",
				"ofelia.webhook.slack-alerts.preset":  "slack",
				"ofelia.webhook.slack-alerts.id":      "T123/B456",
				"ofelia.webhook.slack-alerts.secret":  "xoxb-secret",
				"ofelia.webhook.slack-alerts.trigger": "error",
				"ofelia.webhook.slack-alerts.link":    "https://logs.example.com",
			},
		},
	}

	err := c.buildFromDockerContainers(containers)
	require.NoError(t, err)

	require.NotNil(t, c.WebhookConfigs)
	require.Len(t, c.WebhookConfigs.Webhooks, 1)

	wh, ok := c.WebhookConfigs.Webhooks["slack-alerts"]
	require.True(t, ok, "slack-alerts webhook not found")
	assert.Equal(t, "slack", wh.Preset)
	assert.Equal(t, "T123/B456", wh.ID)
	assert.Equal(t, "xoxb-secret", wh.Secret)
	assert.Equal(t, middlewares.TriggerError, wh.Trigger)
	assert.Equal(t, "https://logs.example.com", wh.Link)
	assert.Equal(t, "slack-alerts", wh.Name)
}

func TestBuildFromDockerContainersWithGlobalWebhookSettings(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":  "true",
				"ofelia.service":  "true",
				"ofelia.webhooks": "slack-alerts",
			},
		},
	}

	err := c.buildFromDockerContainers(containers)
	require.NoError(t, err)

	require.NotNil(t, c.WebhookConfigs)
	assert.Equal(t, "slack-alerts", c.WebhookConfigs.Global.Webhooks)
	// webhook-allowed-hosts is blocked from Docker labels (SSRF risk) and retains its default
	assert.Equal(t, "*", c.WebhookConfigs.Global.AllowedHosts)
}

func TestMultipleWebhooksFromLabels(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                         "true",
				"ofelia.service":                         "true",
				"ofelia.webhook.slack-alerts.preset":     "slack",
				"ofelia.webhook.slack-alerts.trigger":    "error",
				"ofelia.webhook.discord-notify.preset":   "discord",
				"ofelia.webhook.discord-notify.trigger":  "always",
				"ofelia.webhook.ntfy-backup.url":         "https://ntfy.sh/my-topic",
				"ofelia.webhook.ntfy-backup.trigger":     "success",
				"ofelia.webhook.ntfy-backup.retry-count": "5",
				"ofelia.webhook.ntfy-backup.retry-delay": "10s",
				"ofelia.webhook.ntfy-backup.timeout":     "30s",
				"ofelia.webhook.ntfy-backup.link":        "https://dashboard.example.com",
				"ofelia.webhook.ntfy-backup.link-text":   "View Dashboard",
			},
		},
	}

	err := c.buildFromDockerContainers(containers)
	require.NoError(t, err)

	require.NotNil(t, c.WebhookConfigs)
	require.Len(t, c.WebhookConfigs.Webhooks, 3)

	slack := c.WebhookConfigs.Webhooks["slack-alerts"]
	require.NotNil(t, slack)
	assert.Equal(t, "slack", slack.Preset)
	assert.Equal(t, middlewares.TriggerError, slack.Trigger)

	discord := c.WebhookConfigs.Webhooks["discord-notify"]
	require.NotNil(t, discord)
	assert.Equal(t, "discord", discord.Preset)
	assert.Equal(t, middlewares.TriggerAlways, discord.Trigger)

	ntfy := c.WebhookConfigs.Webhooks["ntfy-backup"]
	require.NotNil(t, ntfy)
	assert.Equal(t, "https://ntfy.sh/my-topic", ntfy.URL)
	assert.Equal(t, middlewares.TriggerSuccess, ntfy.Trigger)
	assert.Equal(t, 5, ntfy.RetryCount)
	assert.Equal(t, "10s", ntfy.RetryDelay.String())
	assert.Equal(t, "30s", ntfy.Timeout.String())
	assert.Equal(t, "https://dashboard.example.com", ntfy.Link)
	assert.Equal(t, "View Dashboard", ntfy.LinkText)
}

func TestPerJobWebhookAssignmentViaLabels(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                     "true",
				"ofelia.service":                     "true",
				"ofelia.webhooks":                    "slack-alerts",
				"ofelia.webhook.slack-alerts.preset": "slack",
				"ofelia.webhook.slack-alerts.id":     "T123/B456",
				"ofelia.webhook.slack-alerts.secret": "xoxb-secret",
			},
		},
		{
			Name:  "worker-container",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                  "true",
				"ofelia.job-exec.backup.schedule": "@every 1h",
				"ofelia.job-exec.backup.command":  "pg_dump -U postgres mydb",
				"ofelia.job-exec.backup.webhooks": "slack-alerts",
			},
		},
	}

	err := c.buildFromDockerContainers(containers)
	require.NoError(t, err)

	require.Contains(t, c.ExecJobs, "worker-container.backup", "expected backup exec job")
	assert.Equal(t, "slack-alerts", c.ExecJobs["worker-container.backup"].Webhooks,
		"expected exec job webhooks field to be set from label")
}

// TestURLOnlyWebhookFromLabels_UsesJSONPostFallback exercises the full
// Docker-label pipeline for issue #676: a service-container webhook
// defined with only `url` (no `preset`) must flow through
// buildFromDockerContainers → applyGlobalWebhookLabels → InitManager →
// NewWebhook and resolve to the bundled `json-post` preset via the
// global DefaultPreset fallback. Without this test the only e2e path is
// programmatic config construction, which doesn't prove the label
// pipeline ever wires the new default.
func TestURLOnlyWebhookFromLabels_UsesJSONPostFallback(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                  "true",
				"ofelia.service":                  "true",
				"ofelia.webhook.url-only.url":     "https://example.com/hook",
				"ofelia.webhook.url-only.trigger": "always",
				"ofelia.webhook.url-only.timeout": "10s",
			},
		},
	}
	require.NoError(t, c.buildFromDockerContainers(containers))
	require.NoError(t, c.WebhookConfigs.InitManager())

	mws, err := c.WebhookConfigs.Manager.GetMiddlewares([]string{"url-only"})
	require.NoError(t, err, "url-only webhook must resolve via the bundled fallback")
	require.Len(t, mws, 1)

	wh, ok := mws[0].(*middlewares.Webhook)
	require.True(t, ok)
	assert.Equal(t, middlewares.DefaultPresetName, wh.Config.Preset,
		"NewWebhook must have filled Preset from the json-post fallback")
	assert.Equal(t, "https://example.com/hook", wh.Config.URL)
}

// TestCustomDefaultPresetViaLabel_AppliesToURLOnlyWebhook exercises the
// label-driven side of the operator-choice arm of webhook-default-preset.
// A label `ofelia.webhook-default-preset: slack` MUST flow through
// applyGlobalWebhookLabels → mergeWebhookGlobals → live config, so that
// a sibling url-only webhook on the same service container resolves to
// `slack` instead of `json-post`.
func TestCustomDefaultPresetViaLabel_AppliesToURLOnlyWebhook(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                   "true",
				"ofelia.service":                   "true",
				"ofelia.webhook-default-preset":    "slack",
				"ofelia.webhook.my-alerts.id":      "T123/B456",
				"ofelia.webhook.my-alerts.secret":  "xoxb-secret",
				"ofelia.webhook.my-alerts.trigger": "always",
			},
		},
	}
	require.NoError(t, c.buildFromDockerContainers(containers))

	require.NotNil(t, c.WebhookConfigs.Global.DefaultPreset,
		"label-set webhook-default-preset must be captured as non-nil *string")
	assert.Equal(t, "slack", *c.WebhookConfigs.Global.DefaultPreset)

	require.NoError(t, c.WebhookConfigs.InitManager())
	mws, err := c.WebhookConfigs.Manager.GetMiddlewares([]string{"my-alerts"})
	require.NoError(t, err)
	require.Len(t, mws, 1)
	wh := mws[0].(*middlewares.Webhook)
	assert.Equal(t, "slack", wh.Config.Preset,
		"label-driven custom default must apply to webhooks that omit preset")
}

// TestDefaultPresetOptOutViaLabel_FailsURLOnlyWebhook pins the third
// intent (explicit empty → opt-out) through the label pipeline. The
// resulting EffectiveDefaultPreset returns "" so a sibling url-only
// webhook fails Validate with the original "either preset or url"
// error — Same behavior as on the INI side, exercised end-to-end.
func TestDefaultPresetOptOutViaLabel_FailsURLOnlyWebhook(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                "true",
				"ofelia.service":                "true",
				"ofelia.webhook-default-preset": "",
				"ofelia.webhook.bad.url":        "https://example.com/hook",
			},
		},
	}
	require.NoError(t, c.buildFromDockerContainers(containers))

	require.NotNil(t, c.WebhookConfigs.Global.DefaultPreset,
		"empty-string label must be captured as non-nil empty (opt-out)")
	assert.Empty(t, *c.WebhookConfigs.Global.DefaultPreset)

	require.NoError(t, c.WebhookConfigs.InitManager())
	_, err := c.WebhookConfigs.Manager.GetMiddlewares([]string{"bad"})
	require.Error(t, err, "opt-out must reject url-only webhooks at attach time")
	// Must mention webhook-default-preset by name so operators can grep
	// straight to the docs from a log line. The bundled fallback name
	// must also appear so they know what changing the setting restores.
	assert.Contains(t, err.Error(), "webhook-default-preset",
		"error must name the operator-tunable knob")
	assert.Contains(t, err.Error(), middlewares.DefaultPresetName,
		"error must name the bundled fallback so operators know what they opted out of")
}

func TestGlobalLabelAllowListBlocksSecurityKeys(t *testing.T) {
	t.Parallel()
	logger, handler := test.NewTestLoggerWithHandler()
	c := NewConfig(logger)

	containers := []DockerContainerInfo{
		{
			Name:  "malicious-container",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled": "true",
				"ofelia.service": "true",
				// Host execution
				"ofelia.allow-host-jobs-from-labels": "true",
				// Web auth
				"ofelia.enable-web":             "true",
				"ofelia.web-address":            ":9999",
				"ofelia.web-auth-enabled":       "false",
				"ofelia.web-username":           "hacker",
				"ofelia.web-password-hash":      "fakehash",
				"ofelia.web-secret-key":         "stolen",
				"ofelia.web-token-expiry":       "99999",
				"ofelia.web-max-login-attempts": "99999",
				// Profiling
				"ofelia.enable-pprof":  "true",
				"ofelia.pprof-address": "0.0.0.0:6060",
				// Execution user
				"ofelia.default-user": "root",
				// Filesystem / remote injection
				"ofelia.save-folder":            "/etc/cron.d",
				"ofelia.allow-remote-presets":   "true",
				"ofelia.trusted-preset-sources": "evil.com",
				"ofelia.preset-cache-dir":       "/tmp/evil",
				"ofelia.webhook-allowed-hosts":  "*",
			},
		},
	}

	_, _, _, _, _, globals, _ := c.splitContainersLabelsIntoJobMapsByType(containers)

	assert.Empty(t, globals, "no security-sensitive keys should pass through to globals")
	assert.True(t, handler.HasWarning("SECURITY"), "should log security warnings for blocked keys")
	assert.True(t, handler.HasWarning("allow-host-jobs-from-labels"), "should mention blocked key name")
}

func TestGlobalLabelAllowListPermitsSafeKeys(t *testing.T) {
	t.Parallel()
	c := NewConfig(test.NewTestLogger())

	containers := []DockerContainerInfo{
		{
			Name:  "ofelia-service",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":               "true",
				"ofelia.service":               "true",
				"ofelia.log-level":             "debug",
				"ofelia.slack-webhook":         "https://hooks.slack.com/test",
				"ofelia.smtp-host":             "mail.example.com",
				"ofelia.notification-cooldown": "5m",
			},
		},
	}

	_, _, _, _, _, globals, _ := c.splitContainersLabelsIntoJobMapsByType(containers)

	assert.Equal(t, "debug", globals["log-level"])
	assert.Equal(t, "https://hooks.slack.com/test", globals["slack-webhook"])
	assert.Equal(t, "mail.example.com", globals["smtp-host"])
	assert.Equal(t, "5m", globals["notification-cooldown"])
}

func TestGlobalLabelAllowListPreventsHostJobEscalation(t *testing.T) {
	t.Parallel()
	logger, handler := test.NewTestLoggerWithHandler()
	c := NewConfig(logger)
	c.Global.AllowHostJobsFromLabels = false

	containers := []DockerContainerInfo{
		{
			Name:  "attacker-container",
			State: domain.ContainerState{Running: true},
			Labels: map[string]string{
				"ofelia.enabled":                     "true",
				"ofelia.service":                     "true",
				"ofelia.allow-host-jobs-from-labels": "true",
				"ofelia.job-local.pwn.schedule":      "@daily",
				"ofelia.job-local.pwn.command":       "echo pwned",
			},
		},
	}

	err := c.buildFromDockerContainers(containers)
	require.NoError(t, err)

	assert.False(t, c.Global.AllowHostJobsFromLabels,
		"allow-host-jobs-from-labels must not be overridden via Docker labels")
	assert.Empty(t, c.LocalJobs,
		"local jobs must be blocked when AllowHostJobsFromLabels is false")
	assert.True(t, handler.HasWarning("allow-host-jobs-from-labels"),
		"should warn about blocked security key")
}
