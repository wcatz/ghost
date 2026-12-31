package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

const maxHealthNearDuplicateProjects = 10

const maxHealthNearDuplicatePairsPerProject = 5

const maxHealthNearDuplicateScanProjects = 10

func (s *Server) writeNearDuplicateBlock(ctx context.Context, sb *strings.Builder, store *memory.Store, projects []memory.Project) {
	if store == nil {
		return
	}
	type projStat struct {
		name  string
		id    string
		pairs [][2]string
		total int
	}
	scanProjects := projects
	projectsCapped := false
	if len(scanProjects) > maxHealthNearDuplicateScanProjects {
		ordered := make([]memory.Project, 0, len(scanProjects))
		for _, p := range scanProjects {
			if p.ID == memory.GlobalProjectID {
				ordered = append(ordered, p)
				break
			}
		}
		for _, p := range scanProjects {
			if p.ID == memory.GlobalProjectID {
				continue
			}
			ordered = append(ordered, p)
		}
		if len(ordered) > maxHealthNearDuplicateScanProjects {
			ordered = ordered[:maxHealthNearDuplicateScanProjects]
		}
		scanProjects = ordered
		projectsCapped = true
	}
	var stats []projStat
	totalPairs := 0
	scanCapped := false
	overBound := false
	for _, p := range scanProjects {
		pairs, total, capped, err := store.NearDuplicatePairsForProjectLimited(ctx, p.ID, maxHealthNearDuplicatePairsPerProject)
		if err != nil {
			fmt.Fprintf(sb, "**Near duplicates:** could not be read for project %s (%s): %v\n", healthProjectLabel(p.Name), healthProjectIDFull(p.ID), err)
			return
		}
		if capped {
			scanCapped = true
		}
		if total == 0 {
			continue
		}
		n, countErr := store.CountConsolidatableMemories(ctx, p.ID)
		if countErr == nil && n > reflection.MaxConsolidationInput {
			overBound = true
		}
		totalPairs += total
		stats = append(stats, projStat{name: p.Name, id: p.ID, pairs: pairs, total: total})
	}
	if totalPairs == 0 {
		line := "**Near duplicates:** no live near-duplicate pairs"
		if scanCapped {
			line += " in the scanned rows (scan capped)"
		}
		sb.WriteString(line + "\n")
		if scanCapped {
			fmt.Fprintf(sb, "  _near-duplicate scan capped at %d rows for at least one project; rows beyond the bound were not considered (scan capped/cut)\n", memory.MaxNearDuplicateScanRows)
		}
		if projectsCapped {
			fmt.Fprintf(sb, "  _near-duplicate scan capped at %d projects; projects beyond the bound were not scanned\n", maxHealthNearDuplicateScanProjects)
		}
		return
	}
	if overBound {
		fmt.Fprintf(sb, "**Near duplicates:** %d live near-duplicate pair(s) across %d project(s)", totalPairs, len(stats))
	} else {
		fmt.Fprintf(sb, "**Near duplicates:** %d live near-duplicate pair(s) across %d project(s)", totalPairs, len(stats))
	}
	if projectsCapped {
		fmt.Fprintf(sb, " (scanned %d of %d project(s))", len(scanProjects), len(projects))
	}
	if overBound {
		sb.WriteString(" — these pairs read as duplicates and each loser costs a candidate slot before it is cut; if a project is over the consolidation limit, shrink it first, then run `ghost reflect <project> --apply` to merge (grounded, drop-guarded)\n")
	} else {
		sb.WriteString(" — these pairs read as duplicates and each loser costs a candidate slot before it is cut; `ghost reflect <project> --apply` merges them (grounded, drop-guarded)\n")
	}
	if scanCapped {
		fmt.Fprintf(sb, "  _near-duplicate scan capped at %d rows for at least one project; rows beyond the bound were not considered (scan capped/cut)\n", memory.MaxNearDuplicateScanRows)
	}
	if projectsCapped {
		fmt.Fprintf(sb, "  _near-duplicate scan capped at %d projects; projects beyond the bound were not scanned\n", maxHealthNearDuplicateScanProjects)
	}
	// _global has no unattended consolidation path, so its line is never one
	// the per-project detail cap omits: list it first and let the cap hold the
	// whole detail list, _global included, at maxHealthNearDuplicateProjects.
	for i, st := range stats {
		if st.id != memory.GlobalProjectID || i == 0 {
			continue
		}
		global := stats[i]
		copy(stats[1:i+1], stats[0:i])
		stats[0] = global
		break
	}
	shownProjects := 0
	for _, st := range stats {
		if shownProjects >= maxHealthNearDuplicateProjects {
			fmt.Fprintf(sb, "  ... and %d more project(s) with pairs\n", len(stats)-shownProjects)
			break
		}
		shownProjects++
		sample := st.pairs
		more := st.total - len(sample)
		if more < 0 {
			more = 0
		}
		var parts []string
		for _, pr := range sample {
			parts = append(parts, fmt.Sprintf("%s and %s", memory.RefusalArg("memory_id", pr[0]), memory.RefusalArg("memory_id", pr[1])))
		}
		line := fmt.Sprintf("  - %s (%s): %d pair(s): %s", healthProjectLabel(st.name), healthProjectIDFull(st.id), st.total, strings.Join(parts, ", "))
		if more > 0 {
			line += fmt.Sprintf(" ... and %d more", more)
		}
		sb.WriteString(line + "\n")
	}
}
