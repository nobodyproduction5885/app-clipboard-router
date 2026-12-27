package core

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func validHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && strings.ToLower(s) == s
}
func validID(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 16 && strings.ToLower(s) == s
}
func ValidateState(s State) error {
	if s.Schema != SchemaVersion {
		return errors.New("Unsupported state schema. Preserve the database; no automatic destructive migration is performed.")
	}
	if err := ValidateSettings(s.Settings); err != nil {
		return err
	}
	if s.Revision < 0 || s.NextOrder < 0 || len(s.Jobs) > MaxJobs || len(s.Receipts) > MaxReceipts {
		return errors.New("Invalid state bounds.")
	}
	seen := map[string]bool{}
	orders := map[int64]bool{}
	for _, j := range s.Jobs {
		if !validID(j.ID) || seen[j.ID] || orders[j.Order] || j.Order < 1 || j.Order > s.NextOrder {
			return errors.New("Duplicate or invalid job identity/order.")
		}
		seen[j.ID] = true
		orders[j.Order] = true
		if len(j.Command) > MaxCommandBytes || !utf8.ValidString(j.Command) || strings.TrimSpace(j.Command) == "" || strings.ContainsRune(j.Command, 0) || j.CommandHash != Hash(j.Command) {
			return errors.New("Command integrity failed.")
		}
		if !validHash(j.Source.Key) || j.Source.Key != Hash(j.Source.Profile+"\x00"+j.Source.Route) || len(j.Source.Route) > 4600 || !tokenPattern.MatchString(j.Source.Profile) || !tokenPattern.MatchString(j.Source.BoundSession) || j.Source.BoundTab < 0 {
			return errors.New("Invalid source identity.")
		}
		if _, err := time.Parse(time.RFC3339Nano, j.CreatedAt); err != nil {
			return errors.New("Invalid creation timestamp.")
		}
		switch j.Execution {
		case Captured, Running, Completed, Failed, Cancelled, TimedOut, Interrupted, External:
		default:
			return errors.New("Unknown execution state.")
		}
		switch j.Delivery {
		case NotCopied, CopyPending, Copied, Confirmed, CopyFailed, DeliveryUncertain:
		default:
			return errors.New("Unknown delivery state.")
		}
		if j.Run.ID != "" && (!validID(j.Run.ID) || !validHash(j.Run.ApprovalHash) || !validHash(j.Run.ProgramHash)) {
			return errors.New("Invalid run identity/digests.")
		}
		if j.Execution == Running && (j.Run.ID == "" || j.Run.ApprovalHash == "" || j.Run.Directory == "") {
			return errors.New("Run is missing its approved identity.")
		}
		if j.Execution == Completed && (j.Run.ExitCode == nil || *j.Run.ExitCode != 0) {
			return errors.New("Completed run lacks a zero exit receipt.")
		}
		if (j.Execution == Captured || j.Execution == Running) && j.Output.Available {
			return errors.New("Unfinished output cannot be ready.")
		}
		for _, v := range []Stream{j.Output.Stdout, j.Output.Stderr} {
			if len(v.Text) > MaxStreamBytes || !utf8.ValidString(v.Text) || strings.ContainsRune(v.Text, 0) {
				return errors.New("Invalid or oversized stored output.")
			}
			if v.SHA256 != "" && !validHash(v.SHA256) {
				return errors.New("Invalid output digest.")
			}
		}
		if len(j.Copies) > MaxCopies {
			return errors.New("Copy history exceeds bound.")
		}
		if j.Delivery != NotCopied && len(j.Copies) == 0 {
			return errors.New("Delivery state has no copy receipt.")
		}
		copyIDs := map[string]bool{}
		for _, c := range j.Copies {
			if !validID(c.ID) || copyIDs[c.ID] || !validHash(c.Hash) || c.Target == "" {
				return errors.New("Invalid copy identity.")
			}
			copyIDs[c.ID] = true
			switch c.State {
			case CopyPending, Copied, CopyFailed, Confirmed, DeliveryUncertain:
			default:
				return errors.New("Invalid copy state.")
			}
			if c.State == Confirmed && c.ConfirmedAt == "" {
				return errors.New("Confirmation timestamp missing.")
			}
		}
		if len(j.Copies) > 0 && j.Delivery != j.Copies[len(j.Copies)-1].State {
			return errors.New("Latest copy and delivery states differ.")
		}
		if j.Run.Detail != "" && len(j.Run.Detail) > 4096 {
			return errors.New("Oversized runner diagnostic.")
		}
	}
	receipts := map[string]bool{}
	for _, r := range s.Receipts {
		if !tokenPattern.MatchString(r.Nonce) || receipts[r.Nonce] || !validHash(r.Fingerprint) || !validID(r.JobID) {
			return fmt.Errorf("Invalid capture receipt: %.32s", r.Nonce)
		}
		receipts[r.Nonce] = true
	}
	return nil
}
