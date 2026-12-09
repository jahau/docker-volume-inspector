// Package render writes reports and comparisons for terminals.
package render

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jahau/docker-volume-inspector/internal/model"
)

// TextOptions controls terminal output.
type TextOptions struct {
	Color    bool
	Verbose  bool   // list category reasons and human-review checks per volume
	Category string // only list volumes of this category ("" = all)
}

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiBlue   = "\x1b[34m"
	ansiMag    = "\x1b[35m"
	ansiCyan   = "\x1b[36m"
)

type painter struct{ on bool }

func (p painter) c(code, s string) string {
	if !p.on || s == "" {
		return s
	}
	return code + s + ansiReset
}

// CategoryColor returns the ANSI color used for a category.
func CategoryColor(c string) string {
	switch c {
	case model.CategoryInUse:
		return ansiGreen
	case model.CategoryStoppedOnly:
		return ansiYellow
	case model.CategoryUnreferenced:
		return ansiCyan
	case model.CategoryAnonymousUnreferenced:
		return ansiMag
	case model.CategoryUnknown:
		return ansiRed
	}
	return ""
}

// Safe makes a daemon-provided string safe to print: control characters,
// including ESC, are shown as \xNN so they cannot drive the terminal.
func Safe(s string) string {
	if !strings.ContainsFunc(s, isUnsafe) && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case isUnsafe(r):
			if r < 0x100 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

func isUnsafe(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) ||
		(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) // bidi overrides
}

// Bytes formats a byte count with binary units.
func Bytes(n int64) string {
	if n < 1024 && n > -1024 {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	f := float64(n)
	u := -1
	for (f >= 1024 || f <= -1024) && u < len(units)-1 {
		f /= 1024
		u++
	}
	return strconv.FormatFloat(f, 'f', 1, 64) + " " + units[u]
}

func sizeCell(s model.Size) string {
	switch s.Status {
	case model.SizeAvailable:
		if s.Bytes != nil {
			return Bytes(*s.Bytes)
		}
	case model.SizeNotRequested:
		return "-"
	}
	return "unavailable"
}

func displayName(n string) string {
	if len(n) == 64 && strings.Trim(n, "0123456789abcdef") == "" {
		return n[:12] + "…"
	}
	return n
}

func width(s string) int { return utf8.RuneCountInString(s) }

func pad(s string, w int) string {
	if d := w - width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// Report writes a terminal report.
func Report(w io.Writer, r *model.Report, o TextOptions) error {
	p := painter{o.Color}
	var b strings.Builder
	ver := r.Tool.Version
	fmt.Fprintf(&b, "%s %s\n", p.c(ansiBold, "Docker volume report"), p.c(ansiDim, "("+Safe(r.Tool.Name)+" "+Safe(ver)+", generated "+Safe(r.GeneratedAt)+")"))
	d := r.Daemon
	fmt.Fprintf(&b, "  Daemon      Docker Engine %s, API %s, %s/%s via %s\n", Safe(d.ServerVersion), Safe(d.APIVersion), Safe(d.OS), Safe(d.Arch), Safe(d.Endpoint))
	b.WriteString("  Access      read-only: list and inspect requests only; volume contents are never read\n")
	if r.Options.HostPathsRedacted {
		b.WriteString("  Host paths  redacted (--show-host-paths to show them)\n")
	} else {
		b.WriteString("  Host paths  shown (--show-host-paths); review before sharing this report\n")
	}
	s := r.Summary
	if r.Options.SizesRequested {
		fmt.Fprintf(&b, "  Sizes       %d available (%s known), %d unavailable\n", s.SizesAvailable, Bytes(s.KnownSizeBytes), s.SizesUnavailable)
	} else {
		b.WriteString("  Sizes       not requested (--sizes asks the daemon to measure local volumes)\n")
	}

	fmt.Fprintf(&b, "\n%s %d volumes; %d of %d containers mount volumes\n", p.c(ansiBold, "Summary"), s.Volumes, s.ContainersWithMount, s.ContainersInspected)
	tw := 0
	for _, c := range model.Categories {
		tw = max(tw, width(model.CategoryTitle(c)))
	}
	for _, c := range model.Categories {
		n := s.ByCategory[c]
		line := fmt.Sprintf("  %s %4d", pad(model.CategoryTitle(c), tw), n)
		if n > 0 {
			line = p.c(CategoryColor(c), line)
		}
		b.WriteString(line + "\n")
	}
	fmt.Fprintf(&b, "  drivers: %d local, %d other (unsupported), %d unknown\n",
		s.ByDriverSupport[model.DriverSupported], s.ByDriverSupport[model.DriverUnsupported], s.ByDriverSupport[model.DriverUnknown])

	var rows []model.Volume
	for _, v := range r.Volumes {
		if o.Category == "" || v.Category == o.Category {
			rows = append(rows, v)
		}
	}
	title := "Volumes"
	if o.Category != "" {
		title = fmt.Sprintf("Volumes (category %s: %d of %d)", o.Category, len(rows), len(r.Volumes))
	}
	fmt.Fprintf(&b, "\n%s\n", p.c(ansiBold, title))
	if len(rows) == 0 {
		b.WriteString("  (none)\n")
	} else {
		hdr := []string{"NAME", "DRIVER", "CATEGORY", "SIZE", "REFERENCED BY"}
		wd := []int{width(hdr[0]), width(hdr[1]), width(hdr[2]), width(hdr[3])}
		for _, v := range rows {
			wd[0] = max(wd[0], width(Safe(displayName(v.Name))))
			wd[1] = max(wd[1], width(Safe(v.Driver)))
			wd[2] = max(wd[2], width(v.Category))
			wd[3] = max(wd[3], width(sizeCell(v.Size)))
		}
		indent := 2 + wd[0] + 2 + wd[1] + 2 + wd[2] + 2 + wd[3] + 2
		b.WriteString(p.c(ansiDim, fmt.Sprintf("  %s  %s  %s  %s  %s", pad(hdr[0], wd[0]), pad(hdr[1], wd[1]), pad(hdr[2], wd[2]), pad(hdr[3], wd[3]), hdr[4])) + "\n")
		for _, v := range rows {
			refs := refLines(v)
			first := "-"
			if len(refs) > 0 {
				first = refs[0]
			}
			driver := Safe(v.Driver)
			if v.DriverSupport != model.DriverSupported {
				driver = pad(driver, wd[1])
				driver = p.c(ansiRed, driver)
			} else {
				driver = pad(driver, wd[1])
			}
			fmt.Fprintf(&b, "  %s  %s  %s  %s  %s\n",
				pad(Safe(displayName(v.Name)), wd[0]), driver,
				p.c(CategoryColor(v.Category), pad(v.Category, wd[2])),
				pad(sizeCell(v.Size), wd[3]), first)
			for _, l := range refs[min(1, len(refs)):] {
				fmt.Fprintf(&b, "%s%s\n", strings.Repeat(" ", indent), l)
			}
		}
	}

	var notes []string
	for _, v := range rows {
		if v.Size.Status == model.SizeUnavailable {
			notes = append(notes, fmt.Sprintf("  %s: %s", Safe(displayName(v.Name)), Safe(v.Size.Reason)))
		}
	}
	if len(notes) > 0 {
		fmt.Fprintf(&b, "\n%s\n%s\n", p.c(ansiBold, "Unavailable sizes"), strings.Join(notes, "\n"))
	}
	var unsup []string
	for _, v := range rows {
		if v.DriverSupport != model.DriverSupported {
			d := v.Driver
			if d == "" {
				d = "(none reported)"
			}
			unsup = append(unsup, fmt.Sprintf("  %s: driver %s (%s): sizes and data location are not known to this tool", Safe(displayName(v.Name)), Safe(d), v.DriverSupport))
		}
	}
	if len(unsup) > 0 {
		fmt.Fprintf(&b, "\n%s\n%s\n", p.c(ansiBold, "Unsupported or unknown drivers"), strings.Join(unsup, "\n"))
	}

	if o.Verbose && len(rows) > 0 {
		fmt.Fprintf(&b, "\n%s\n", p.c(ansiBold, "Details"))
		for _, v := range rows {
			fmt.Fprintf(&b, "  %s\n", p.c(ansiBold, Safe(v.Name)))
			fmt.Fprintf(&b, "    category: %s (%s)\n", p.c(CategoryColor(v.Category), v.Category), Safe(v.CategoryReason))
			if v.Anonymous {
				fmt.Fprintf(&b, "    anonymous: yes (%s)\n", Safe(v.AnonymousEvidence))
			}
			if v.CreatedAt != "" {
				fmt.Fprintf(&b, "    created: %s\n", Safe(v.CreatedAt))
			}
			b.WriteString("    before removing, verify:\n")
			for _, h := range v.HumanReview {
				fmt.Fprintf(&b, "      - %s\n", Safe(h))
			}
		}
	}

	if len(r.Warnings) > 0 {
		fmt.Fprintf(&b, "\n%s\n", p.c(ansiYellow+ansiBold, "Warnings"))
		for _, wn := range r.Warnings {
			fmt.Fprintf(&b, "  - %s\n", Safe(wn))
		}
	}
	b.WriteString("\n" + p.c(ansiBold, "Not a deletion list.") + " \"unreferenced\" means no container on this daemon references\n" +
		"the volume, not that it is safe to delete. Backups, Compose projects and use outside Docker\n" +
		"need a human check")
	if o.Verbose {
		b.WriteString(" (listed per volume above).\n")
	} else {
		b.WriteString(": --verbose or the JSON report lists them per volume.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func refLines(v model.Volume) []string {
	var out []string
	for _, r := range v.References {
		var attrs []string
		attrs = append(attrs, r.State)
		if !r.ReadWrite {
			attrs = append(attrs, "ro")
		}
		if r.Kind == model.RefBindIntoVolume {
			attrs = append(attrs, "bind mount of volume dir")
		}
		out = append(out, fmt.Sprintf("%s (%s) -> %s", Safe(r.ContainerName), Safe(strings.Join(attrs, ", ")), Safe(r.Destination)))
	}
	return out
}

// Comparison writes a terminal comparison.
func Comparison(w io.Writer, c *model.Comparison, color bool) error {
	p := painter{color}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", p.c(ansiBold, "Snapshot comparison"))
	fmt.Fprintf(&b, "  old  %s  Docker %s  %d volumes\n", Safe(c.Old.GeneratedAt), Safe(c.Old.ServerVersion), c.Old.Volumes)
	fmt.Fprintf(&b, "  new  %s  Docker %s  %d volumes\n", Safe(c.New.GeneratedAt), Safe(c.New.ServerVersion), c.New.Volumes)

	tw := len("category")
	for _, cc := range c.CategoryCounts {
		tw = max(tw, width(cc.Category))
	}
	fmt.Fprintf(&b, "\n  %s  %5s  %5s\n", pad("category", tw), "old", "new")
	for _, cc := range c.CategoryCounts {
		line := fmt.Sprintf("  %s  %5d  %5d", pad(cc.Category, tw), cc.Old, cc.New)
		if cc.Old != cc.New {
			line = p.c(ansiBold, line)
		}
		b.WriteString(line + "\n")
	}

	fmt.Fprintf(&b, "\n%s\n", p.c(ansiBold, fmt.Sprintf("Added (%d)", len(c.Added))))
	for _, v := range c.Added {
		fmt.Fprintf(&b, "  %s %s  %s  %s  %d reference(s)  size %s\n", p.c(ansiGreen, "+"), Safe(v.Name), Safe(v.Driver), p.c(CategoryColor(v.Category), v.Category), v.References, sizeCell(v.Size))
	}
	fmt.Fprintf(&b, "\n%s\n", p.c(ansiBold, fmt.Sprintf("Removed (%d)", len(c.Removed))))
	for _, v := range c.Removed {
		fmt.Fprintf(&b, "  %s %s  %s  %s  %d reference(s)  size %s\n", p.c(ansiRed, "-"), Safe(v.Name), Safe(v.Driver), v.Category, v.References, sizeCell(v.Size))
	}
	fmt.Fprintf(&b, "\n%s\n", p.c(ansiBold, fmt.Sprintf("Changed (%d)", len(c.Changed))))
	for _, ch := range c.Changed {
		fmt.Fprintf(&b, "  %s %s\n", p.c(ansiYellow, "~"), Safe(ch.Name))
		for _, f := range ch.Fields {
			line := fmt.Sprintf("%s: %s -> %s", Safe(f.Field), humanField(f.Old), humanField(f.New))
			if f.Field == "size" && ch.SizeDeltaBytes != nil {
				sign := "+"
				if *ch.SizeDeltaBytes < 0 {
					sign = ""
				}
				line += " (" + sign + Bytes(*ch.SizeDeltaBytes) + ")"
			}
			fmt.Fprintf(&b, "      %s\n", line)
		}
		for _, r := range ch.ReferencesAdded {
			fmt.Fprintf(&b, "      %s reference %s (%s) -> %s\n", p.c(ansiGreen, "+"), Safe(r.ContainerName), Safe(r.State), Safe(r.Destination))
		}
		for _, r := range ch.ReferencesRemoved {
			fmt.Fprintf(&b, "      %s reference %s (%s) -> %s\n", p.c(ansiRed, "-"), Safe(r.ContainerName), Safe(r.State), Safe(r.Destination))
		}
		for _, r := range ch.ReferencesChanged {
			var parts []string
			for _, f := range r.Fields {
				parts = append(parts, fmt.Sprintf("%s %s -> %s", f.Field, Safe(f.Old), Safe(f.New)))
			}
			fmt.Fprintf(&b, "      %s reference %s -> %s: %s\n", p.c(ansiYellow, "*"), Safe(r.ContainerName), Safe(r.Destination), strings.Join(parts, ", "))
		}
	}
	fmt.Fprintf(&b, "\nUnchanged: %d volume(s)\n", c.UnchangedCount)
	if len(c.Warnings) > 0 {
		fmt.Fprintf(&b, "\n%s\n", p.c(ansiYellow+ansiBold, "Warnings"))
		for _, wn := range c.Warnings {
			fmt.Fprintf(&b, "  - %s\n", Safe(wn))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func humanField(s string) string {
	if n, ok := strings.CutSuffix(s, " bytes"); ok {
		if v, err := strconv.ParseInt(n, 10, 64); err == nil {
			return Bytes(v)
		}
	}
	return Safe(s)
}
