package ui

import (
	"fmt"
	"image/color"
	"net/url"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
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

type patchStatus uint8

const (
	patchPast patchStatus = iota
	patchNext
	patchFuture
)

type expansionStyle struct {
	name   string
	short  string
	accent color.Color
	bg     color.Color
	border color.Color
}

var expansionStyles = [3]expansionStyle{
	{
		name:   "Vanilla",
		short:  "VANILLA",
		accent: hexColor("#f0c674"),
		bg:     color.NRGBA{R: 46, G: 37, B: 22, A: 220},
		border: color.NRGBA{R: 138, G: 109, B: 59, A: 180},
	},
	{
		name:   "The Burning Crusade",
		short:  "TBC",
		accent: hexColor("#7ce3a5"),
		bg:     color.NRGBA{R: 18, G: 44, B: 34, A: 220},
		border: color.NRGBA{R: 60, G: 135, B: 96, A: 180},
	},
	{
		name:   "Wrath of the Lich King",
		short:  "WOTLK",
		accent: hexColor("#91dcff"),
		bg:     color.NRGBA{R: 17, G: 41, B: 62, A: 220},
		border: color.NRGBA{R: 72, G: 138, B: 182, A: 180},
	},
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

	statuses := make([]patchStatus, len(contentPatches))
	nextIdx := -1
	for i, patch := range contentPatches {
		if patch.date.Before(today) {
			statuses[i] = patchPast
		} else if nextIdx < 0 {
			statuses[i] = patchNext
			nextIdx = i
		} else {
			statuses[i] = patchFuture
		}
	}

	overview := buildTimelineOverview(tr, statuses, nextIdx, today)

	// Keep wrapped copy inside the scroll so height adapts to viewport width.
	stages := container.New(layout.NewCustomPaddedVBoxLayout(0),
		container.New(layout.NewCustomPaddedLayout(0, 8, 0, 0), flushText(intro)),
		container.New(layout.NewCustomPaddedLayout(0, 14, 0, 0), overview),
	)

	for i, patch := range contentPatches {
		name := tr("Launch")
		if i > 0 {
			name = tr("Patch %d", i)
		}
		st := statuses[i]
		nameLabel := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		nameLabel.SizeName = theme.SizeNameSubHeadingText

		levelLabel := widget.NewLabelWithStyle(tr("Item level %d", patch.itemLevel), fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
		levelPill := timelinePill(levelLabel, st == patchNext)

		dateLabel := wrappedLabel(dateText(patch.date))
		dateLabel.Importance = widget.LowImportance
		if st == patchNext {
			dateLabel.SetText(tr("%s · Next scheduled", dateLabel.Text))
			dateLabel.Importance = widget.HighImportance
			dateLabel.TextStyle.Bold = true
		}

		headerLeft := container.NewHBox(flushText(nameLabel))
		if badge := timelineStatusBadge(tr, st, patch.date, today); badge != nil {
			headerLeft.Add(container.NewCenter(badge))
		}
		cardHeader := container.NewBorder(nil, nil, nil, container.NewCenter(levelPill), headerLeft)

		raidRows := container.New(layout.NewCustomPaddedVBoxLayout(6))
		for group, raids := range patch.raids {
			if raids == "" {
				continue
			}
			raidRows.Add(timelineRaidRow(expansionStyles[group], raids))
		}

		divider := canvas.NewRectangle(color.NRGBA{R: 48, G: 74, B: 99, A: 140})
		divider.SetMinSize(fyne.NewSize(1, 1))

		body := container.New(layout.NewCustomPaddedVBoxLayout(6),
			cardHeader,
			flushText(dateLabel),
			divider,
			raidRows,
		)
		patchCard := timelinePatchCard(body, st)

		isFirst := i == 0
		isLast := i == len(contentPatches)-1
		nextIsPastOrNext := !isLast && statuses[i+1] != patchFuture
		track := newTimelineTrackNode(st, isFirst, isLast, nextIsPastOrNext)

		bottomPad := float32(12)
		if isLast {
			bottomPad = 4
		}
		cardSlot := container.New(layout.NewCustomPaddedLayout(0, bottomPad, 10, 0), patchCard)
		stages.Add(container.NewBorder(nil, nil, track, nil, cardSlot))
	}

	// Fyne draws the scrollbar over the contents, so keep item levels clear of it.
	rows := container.New(layout.NewCustomPaddedLayout(0, 0, 0, theme.ScrollBarSize()*2), stages)
	return container.NewBorder(heading, nil, nil, nil, container.NewVScroll(rows))
}

func buildTimelineOverview(tr translate, statuses []patchStatus, nextIdx int, today time.Time) fyne.CanvasObject {
	bg := canvas.NewRectangle(color.NRGBA{R: 12, G: 24, B: 38, A: 235})
	bg.StrokeColor = hexColor(colorBorder)
	bg.StrokeWidth = 1
	bg.CornerRadius = 10

	items := make([]fyne.CanvasObject, 0, len(contentPatches))
	for i, patch := range contentPatches {
		st := statuses[i]
		label := tr("Launch")
		if i > 0 {
			label = fmt.Sprintf("P%d", i)
		}
		var barColor color.Color = color.NRGBA{R: 42, G: 64, B: 86, A: 200}
		titleColor := hexColor(colorMuted)
		ilvlColor := hexColor(colorMuted)
		switch st {
		case patchPast:
			barColor = hexColor(colorGreen)
			titleColor = hexColor(colorGreen)
			ilvlColor = hexColor(colorText)
		case patchNext:
			barColor = hexColor(colorBlue)
			titleColor = hexColor(colorBlue)
			ilvlColor = hexColor(colorText)
		}
		bar := canvas.NewRectangle(barColor)
		bar.CornerRadius = 2
		bar.SetMinSize(fyne.NewSize(0, 4))

		stepName := canvas.NewText(label, titleColor)
		stepName.TextSize = 12
		stepName.TextStyle.Bold = true
		stepName.Alignment = fyne.TextAlignCenter

		ilvl := canvas.NewText(tr("iLvl %d", patch.itemLevel), ilvlColor)
		ilvl.TextSize = 11
		ilvl.Alignment = fyne.TextAlignCenter

		items = append(items, container.New(layout.NewCustomPaddedVBoxLayout(3), bar, stepName, ilvl))
	}

	summaryText := tr("All patches live")
	summaryColor := hexColor(colorGreen)
	if nextIdx >= 0 {
		days := int(contentPatches[nextIdx].date.Sub(today).Hours() / 24)
		name := tr("Launch")
		if nextIdx > 0 {
			name = tr("Patch %d", nextIdx)
		}
		summaryText = fmt.Sprintf("%s · %s", name, formatDaysCountdown(tr, days))
		summaryColor = hexColor(colorBlue)
	}
	headerLeft := canvas.NewText(tr("PROGRESSION"), hexColor(colorMuted))
	headerLeft.TextSize = 11
	headerLeft.TextStyle.Bold = true
	headerRight := canvas.NewText(summaryText, summaryColor)
	headerRight.TextSize = 12
	headerRight.TextStyle.Bold = true

	content := container.New(layout.NewCustomPaddedVBoxLayout(8),
		container.NewBorder(nil, nil, headerLeft, headerRight),
		container.NewGridWithColumns(len(items), items...),
	)
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(10, 10, 14, 14), content))
}

func timelinePatchCard(content fyne.CanvasObject, st patchStatus) fyne.CanvasObject {
	var bgColor color.Color = color.NRGBA{R: 13, G: 26, B: 41, A: 235}
	strokeColor := hexColor(colorBorder)
	var strokeWidth float32 = 1
	switch st {
	case patchNext:
		bgColor = color.NRGBA{R: 19, G: 40, B: 62, A: 245}
		strokeColor = hexColor(colorBlue)
		strokeWidth = 1.5
	case patchPast:
		bgColor = color.NRGBA{R: 13, G: 31, B: 38, A: 235}
		strokeColor = color.NRGBA{R: 62, G: 122, B: 94, A: 220}
	}
	bg := canvas.NewRectangle(bgColor)
	bg.StrokeColor = strokeColor
	bg.StrokeWidth = strokeWidth
	bg.CornerRadius = 10

	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(12, 12, 14, 14), content))
}

func timelinePill(label *widget.Label, highlight bool) fyne.CanvasObject {
	bgColor := hexColor(colorButton)
	strokeColor := hexColor(colorBorder)
	if highlight {
		bgColor = color.NRGBA{R: 27, G: 66, B: 96, A: 255}
		strokeColor = hexColor(colorBlue)
	}
	bg := canvas.NewRectangle(bgColor)
	bg.StrokeColor = strokeColor
	bg.StrokeWidth = 1
	bg.CornerRadius = 7
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(-2, -2, 8, 8), label))
}

func timelineStatusBadge(tr translate, st patchStatus, patchDate, today time.Time) fyne.CanvasObject {
	var text string
	var textColor, bgColor, borderColor color.Color
	switch st {
	case patchPast:
		text = tr("Unlocked")
		textColor = hexColor(colorGreen)
		bgColor = color.NRGBA{R: 20, G: 52, B: 40, A: 235}
		borderColor = color.NRGBA{R: 70, G: 145, B: 108, A: 200}
	case patchNext:
		days := int(patchDate.Sub(today).Hours() / 24)
		text = formatDaysCountdown(tr, days)
		textColor = hexColor(colorBlue)
		bgColor = color.NRGBA{R: 20, G: 54, B: 82, A: 245}
		borderColor = color.NRGBA{R: 110, G: 195, B: 235, A: 210}
	default:
		return nil
	}
	bg := canvas.NewRectangle(bgColor)
	bg.StrokeColor = borderColor
	bg.StrokeWidth = 1
	bg.CornerRadius = 6
	label := canvas.NewText(text, textColor)
	label.TextSize = 11
	label.TextStyle.Bold = true
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(2, 2, 8, 8), label))
}

func formatDaysCountdown(tr translate, days int) string {
	switch {
	case days <= 0:
		return tr("Today")
	case days == 1:
		return tr("In 1 day")
	default:
		return tr("In %d days", days)
	}
}

func timelineRaidRow(style expansionStyle, raids string) fyne.CanvasObject {
	accent := canvas.NewRectangle(style.accent)
	accent.CornerRadius = 1.5
	accent.SetMinSize(fyne.NewSize(3, 18))

	tagBG := canvas.NewRectangle(style.bg)
	tagBG.StrokeColor = style.border
	tagBG.StrokeWidth = 1
	tagBG.CornerRadius = 5

	tagText := canvas.NewText(style.short, style.accent)
	tagText.TextSize = 11
	tagText.TextStyle.Bold = true
	tagText.Alignment = fyne.TextAlignCenter

	tag := container.NewStack(tagBG, container.New(layout.NewCustomPaddedLayout(3, 3, 6, 6), tagText))
	badge := container.NewGridWrap(fyne.NewSize(72, tag.MinSize().Height), tag)

	raidLabel := wrappedLabel(raids)
	left := container.New(layout.NewCustomPaddedLayout(2, 0, 0, 8), container.NewHBox(accent, container.NewCenter(badge)))
	return container.NewBorder(nil, nil, container.NewVBox(left), nil, flushText(raidLabel))
}

func newTimelineTrackNode(st patchStatus, isFirst, isLast, bottomActive bool) fyne.CanvasObject {
	topColor := color.Color(color.Transparent)
	if !isFirst {
		switch st {
		case patchPast, patchNext:
			topColor = color.NRGBA{R: 110, G: 196, B: 152, A: 200}
		default:
			topColor = color.NRGBA{R: 48, G: 74, B: 99, A: 180}
		}
	}
	bottomColor := color.Color(color.Transparent)
	if !isLast {
		if bottomActive {
			bottomColor = color.NRGBA{R: 110, G: 196, B: 152, A: 200}
		} else {
			bottomColor = color.NRGBA{R: 48, G: 74, B: 99, A: 180}
		}
	}

	topLine := canvas.NewRectangle(topColor)
	bottomLine := canvas.NewRectangle(bottomColor)

	halo := canvas.NewCircle(color.Transparent)
	dot := canvas.NewCircle(hexColor(colorCard))
	dot.StrokeColor = hexColor(colorBorder)
	dot.StrokeWidth = 2
	core := canvas.NewCircle(color.Transparent)

	switch st {
	case patchPast:
		dot.FillColor = hexColor(colorGreen)
		dot.StrokeColor = hexColor(colorGreen)
		core.FillColor = hexColor(colorBG)
	case patchNext:
		halo.FillColor = color.NRGBA{R: 145, G: 220, B: 255, A: 55}
		dot.FillColor = hexColor(colorBlue)
		dot.StrokeColor = hexColor(colorText)
		dot.StrokeWidth = 1.5
		core.FillColor = hexColor(colorText)
	}

	return container.New(timelineTrackLayout{}, topLine, bottomLine, halo, dot, core)
}

type timelineTrackLayout struct{}

func (timelineTrackLayout) MinSize([]fyne.CanvasObject) fyne.Size {
	return fyne.NewSize(26, 48)
}

func (timelineTrackLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	topLine, bottomLine, halo, dot, core := objects[0], objects[1], objects[2], objects[3], objects[4]
	cx := size.Width / 2
	cy := float32(28)
	const lineWidth = 2

	topLine.Move(fyne.NewPos(cx-lineWidth/2, 0))
	topLine.Resize(fyne.NewSize(lineWidth, max(0, cy-6)))

	bottomLine.Move(fyne.NewPos(cx-lineWidth/2, cy+6))
	bottomLine.Resize(fyne.NewSize(lineWidth, max(0, size.Height-(cy+6))))

	const haloSize = 24
	halo.Move(fyne.NewPos(cx-haloSize/2, cy-haloSize/2))
	halo.Resize(fyne.NewSquareSize(haloSize))

	const dotSize = 13
	dot.Move(fyne.NewPos(cx-dotSize/2, cy-dotSize/2))
	dot.Resize(fyne.NewSquareSize(dotSize))

	const coreSize = 5
	core.Move(fyne.NewPos(cx-coreSize/2, cy-coreSize/2))
	core.Resize(fyne.NewSquareSize(coreSize))
}
