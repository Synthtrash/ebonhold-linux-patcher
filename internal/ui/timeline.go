package ui

import (
	"fmt"
	"net/url"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// ponytail: The website bundles these dates in JavaScript. Ship a dated snapshot
// rather than scraping the site; use a live feed if Ebonhold publishes one.
var timelineChecked = time.Date(2026, time.November, 27, 0, 0, 0, 0, time.UTC)
var contentPatches = [...]struct {
	date      time.Time
	itemLevel int
	raids     [3]string // Vanilla, The Burning Crusade, Wrath of the Lich King.
}{
	{time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC), 213, [3]string{
		"Molten Core", "Karazhan, Gruul's Lair, Magtheridon's Lair", "Naxxramas, Eye of Eternity, Obsidian Sanctum",
	}},
	{time.Date(2027, time.February, 1, 0, 0, 0, 0, time.UTC), 226, [3]string{
		"Blackwing Lair", "Serpentshrine Cavern, Tempest Keep", "Ulduar",
	}},
	{time.Date(2027, time.March, 15, 0, 0, 0, 0, time.UTC), 239, [3]string{
		"Zul'Gurub", "Zul'Aman", "Onyxia's Lair",
	}},
	{time.Date(2027, time.May, 3, 0, 0, 0, 0, time.UTC), 252, [3]string{
		"Ruins of Ahn'Qiraj (AQ20), Temple of Ahn'Qiraj (AQ40)", "Mount Hyjal, Black Temple", "Icecrown Citadel",
	}},
	{time.Date(2027, time.June, 14, 0, 0, 0, 0, time.UTC), 265, [3]string{
		"", "Sunwell Plateau", "Ruby Sanctum",
	}},
}

func newTimelineView(tr translate, now time.Time) fyne.CanvasObject {
	dateText := func(date time.Time) string {
		return fmt.Sprintf("%d %s %d", date.Day(), tr(date.Month().String()[:3]), date.Year())
	}
	title := widget.NewLabelWithStyle(tr("Content patch timeline"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	title.SizeName = theme.SizeNameHeadingText
	site := &url.URL{Scheme: "https", Host: "project-ebonhold.com", Path: "/timeline"}
	latest := widget.NewHyperlink(tr("View current schedule"), site)
	heading := container.NewBorder(nil, nil, nil, container.NewCenter(latest), flushText(title))
	intro := wrappedLabel(tr("Level 80 raids by patch. Schedule checked %s; dates may change.", dateText(timelineChecked)))
	intro.Importance = widget.LowImportance

	year, month, day := now.Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	nextMarked := false
	expansions := [...]string{"Vanilla", "The Burning Crusade", "Wrath of the Lich King"}
	// Keep the wrapped copy in the scroll: its height depends on the viewport.
	stages := container.NewVBox(flushText(intro))
	for i, patch := range contentPatches {
		name := tr("Launch")
		if i > 0 {
			name = tr("Patch %d", i)
		}
		nameLabel := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		level := widget.NewLabel(tr("Item level %d", patch.itemLevel))
		level.Importance = widget.LowImportance
		date := wrappedLabel(dateText(patch.date))
		date.Importance = widget.LowImportance
		if !nextMarked && !patch.date.Before(today) {
			date.SetText(tr("%s · Next scheduled", date.Text))
			date.Importance = widget.MediumImportance
			date.TextStyle.Bold = true
			nextMarked = true
		}
		rows := make([]fyne.CanvasObject, 0, 2*len(patch.raids))
		for group, raids := range patch.raids {
			if raids == "" {
				continue
			}
			expansion := widget.NewLabel(tr(expansions[group]))
			expansion.Importance = widget.LowImportance
			rows = append(rows, expansion, wrappedLabel(raids))
		}
		stages.Add(widget.NewSeparator())
		stages.Add(container.NewVBox(
			container.NewBorder(nil, nil, nil, flushText(level), flushText(nameLabel)),
			flushText(date),
			container.New(layout.NewFormLayout(), rows...),
		))
	}
	// Fyne draws the scrollbar over the contents, so keep item levels clear of it.
	rows := container.New(layout.NewCustomPaddedLayout(0, 0, 0, theme.ScrollBarSize()*2), stages)
	return container.NewBorder(heading, nil, nil, nil, container.NewVScroll(rows))
}
