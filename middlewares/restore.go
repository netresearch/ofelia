// Copyright (c) 2025-2026 Netresearch DTT GmbH
// SPDX-License-Identifier: MIT

package middlewares

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lufox-digital/ofelia/core"
)

// savedExecution represents the JSON structure saved by the Save middleware.
// The JSON field names match the Save middleware's output format (PascalCase).
//
//nolint:tagliatelle // JSON format is defined by the Save middleware, must match exactly
type savedExecution struct {
	Job struct {
		Name string `json:"Name"`
	} `json:"Job"`
	Execution struct {
		ID        string        `json:"ID"`
		Date      time.Time     `json:"Date"`
		Duration  time.Duration `json:"Duration"`
		IsRunning bool          `json:"IsRunning"`
		Failed    bool          `json:"Failed"`
		Skipped   bool          `json:"Skipped"`
	} `json:"Execution"`
}

// restoredEntry holds a parsed execution ready for restoration.
type restoredEntry struct {
	JobName   string
	Execution *core.Execution
}

// RestoreHistory restores job history from saved JSON files in the save folder.
// It populates the in-memory history of jobs that support SetLastRun.
// Only files newer than maxAge are restored.
func RestoreHistory(saveFolder string, maxAge time.Duration, jobs []core.Job, logger *slog.Logger) error {
	if saveFolder == "" {
		return nil
	}

	// Validate save folder - skip silently if invalid
	if DefaultSanitizer.ValidateSaveFolder(saveFolder) != nil {
		return nil //nolint:nilerr // Intentionally skip invalid folders
	}

	// Check if folder exists
	info, err := os.Stat(saveFolder)
	if os.IsNotExist(err) {
		logger.Debug(fmt.Sprintf("Save folder %q does not exist, skipping history restoration", saveFolder))
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat save folder: %w", err)
	}
	if !info.IsDir() {
		return nil
	}

	// Build job lookup map
	jobsByName := make(map[string]core.Job)
	for _, job := range jobs {
		jobsByName[job.GetName()] = job
	}

	// Find and parse JSON files
	cutoff := time.Now().Add(-maxAge)
	entries, err := parseHistoryFiles(saveFolder, cutoff, logger)
	if err != nil {
		logger.Warn(fmt.Sprintf("Error scanning save folder: %v", err))
		return nil // Don't fail startup for restore errors
	}

	if len(entries) == 0 {
		logger.Debug("No history files found to restore")
		return nil
	}

	// Group entries by job name and sort by date
	entriesByJob := make(map[string][]*restoredEntry)
	for _, entry := range entries {
		entriesByJob[entry.JobName] = append(entriesByJob[entry.JobName], entry)
	}

	restoredCount := 0
	restoredJobCount := 0
	for jobName, jobEntries := range entriesByJob {
		n := restoreJobEntries(jobName, jobEntries, jobsByName, logger)
		if n > 0 {
			restoredCount += n
			restoredJobCount++
		}
	}

	if restoredCount > 0 {
		logger.Info(fmt.Sprintf("Restored %d history entries for %d job(s) from saved files", restoredCount, restoredJobCount))
	}

	return nil
}

// restoreJobEntries applies the saved executions for a single job to its
// in-memory history. It returns the number of executions restored (0 if the
// job is unknown or does not support SetLastRun).
func restoreJobEntries(jobName string, jobEntries []*restoredEntry, jobsByName map[string]core.Job, logger *slog.Logger) int {
	job, exists := jobsByName[jobName]
	if !exists {
		logger.Debug(fmt.Sprintf("Skipping history for unknown job %q", jobName))
		return 0
	}

	// Check if job supports SetLastRun
	setter, ok := job.(interface{ SetLastRun(*core.Execution) })
	if !ok {
		logger.Debug(fmt.Sprintf("Job %q does not support history restoration", jobName))
		return 0
	}

	// Sort by date ascending (oldest first) so SetLastRun works correctly
	sort.Slice(jobEntries, func(i, j int) bool {
		return jobEntries[i].Execution.Date.Before(jobEntries[j].Execution.Date)
	})

	// Restore each execution
	for _, entry := range jobEntries {
		setter.SetLastRun(entry.Execution)
	}
	return len(jobEntries)
}

// parseHistoryFiles scans the save folder for JSON files and parses them.
func parseHistoryFiles(saveFolder string, cutoff time.Time, logger *slog.Logger) ([]*restoredEntry, error) {
	var entries []*restoredEntry

	// Resolve save folder to absolute path for containment check
	absSaveFolder, err := filepath.Abs(saveFolder)
	if err != nil {
		return nil, fmt.Errorf("resolve save folder: %w", err)
	}

	err = filepath.Walk(saveFolder, func(path string, info os.FileInfo, walkErr error) error {
		entry := processHistoryFile(path, info, walkErr, absSaveFolder, cutoff, logger)
		if entry != nil {
			entries = append(entries, entry)
		}
		return nil
	})
	if err != nil {
		return entries, fmt.Errorf("walk save folder: %w", err)
	}
	return entries, nil
}

// processHistoryFile evaluates a single Walk entry and returns a parsed
// restoredEntry when the file passes all filters, or nil to skip it.
func processHistoryFile(
	path string, info os.FileInfo, walkErr error,
	absSaveFolder string, cutoff time.Time, logger *slog.Logger,
) *restoredEntry {
	if walkErr != nil {
		return nil // Intentionally skip inaccessible files
	}

	// Only process .json files
	if info.IsDir() || !strings.HasSuffix(info.Name(), ".json") {
		return nil
	}

	// Skip files older than cutoff based on modification time (quick filter)
	if info.ModTime().Before(cutoff) {
		return nil
	}

	// Verify path is within save folder (defense in depth for G304)
	absPath, absErr := filepath.Abs(path)
	if absErr != nil {
		return nil // Intentionally skip invalid paths
	}
	// Use filepath.Rel rather than a string prefix so "/tmp/save_other" is not
	// treated as inside "/tmp/save" (partial-name match).
	rel, relErr := filepath.Rel(absSaveFolder, absPath)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil // Intentionally skip paths outside the save folder
	}

	// Parse the JSON file
	entry, err := parseHistoryFile(absPath)
	if err != nil {
		logger.Debug(fmt.Sprintf("Skipping invalid history file %q: %v", path, err))
		return nil
	}

	// Skip if execution date is too old
	if entry.Execution.Date.Before(cutoff) {
		return nil
	}

	return entry
}

// parseHistoryFile reads and parses a single JSON history file.
// The path is validated by parseHistoryFiles to be within the save folder.
func parseHistoryFile(path string) (*restoredEntry, error) {
	data, err := os.ReadFile(path) //#nosec G304 -- path is validated to be within save folder
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}

	var saved savedExecution
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}

	// Validate required fields
	if saved.Job.Name == "" {
		return nil, os.ErrInvalid
	}

	// Convert to core.Execution
	exec := &core.Execution{
		ID:        saved.Execution.ID,
		Date:      saved.Execution.Date,
		Duration:  saved.Execution.Duration,
		IsRunning: false, // Never restore as running
		Failed:    saved.Execution.Failed,
		Skipped:   saved.Execution.Skipped,
	}

	return &restoredEntry{
		JobName:   saved.Job.Name,
		Execution: exec,
	}, nil
}
