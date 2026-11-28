package ui

import (
	"context"
	"image/color"
	"net/url"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func newNewsView(ctx context.Context, tr translate, fetch func(context.Context) ([]launcher.NewsArticle, error), showNews, previewChanged func()) (tab, preview fyne.CanvasObject, load func()) {
	site := url.URL{Scheme: "https", Host: "project-ebonhold.com", Path: "/news"}
	allNews := widget.NewHyperlink(tr("On the Ebonhold website"), &site)
	title := canvas.NewText(tr("Project Ebonhold news"), hexColor(colorText))
	title.TextSize = 26
	title.TextStyle.Bold = true
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	status.Hide()
	previewStatus := widget.NewLabel("")
	previewStatus.Importance = widget.LowImportance
	previewStatus.Wrapping = fyne.TextWrapWord
	previewStatusRow := flushText(previewStatus)
	previewStatusRow.Hide()
	previewEntries := container.NewVBox()
	previewTitle := canvas.NewText(tr("Latest news"), hexColor(colorText))
	previewTitle.TextSize = 16
	previewTitle.TextStyle.Bold = true
	var selectSection func(int)
	viewAll := widget.NewButton(tr("All news"), func() {
		selectSection(0)
		showNews()
	})
	viewAll.Importance = widget.LowImportance
	previewHeader := container.NewBorder(nil, nil, nil, viewAll, container.NewHBox(container.NewCenter(previewTitle)))
	playerGuide := widget.NewHyperlink(tr("Player Guide"), &url.URL{Scheme: "https", Host: "www.project-ebonhold.com", Path: "/support/player-guide-v2"})
	viewTimeline := widget.NewButton(tr("Timeline"), func() {
		selectSection(1)
		showNews()
	})
	viewTimeline.Importance = widget.LowImportance
	previewLinks := container.NewBorder(nil, nil, container.NewCenter(flushText(playerGuide)), viewTimeline)
	previewPanel := container.NewVBox(previewHeader, previewStatusRow, previewEntries, widget.NewSeparator(), previewLinks)
	setStatus := func(text string) {
		status.SetText(text)
		status.Show()
		if len(previewEntries.Objects) == 0 {
			previewStatus.SetText(text)
			previewStatusRow.Show()
			previewPanel.Refresh()
			previewChanged()
		}
	}
	entries := container.New(layout.NewCustomPaddedVBoxLayout(10))
	scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(6, 4, 0, theme.ScrollBarSize()*2), entries))
	refresh := widget.NewButtonWithIcon(tr("Refresh"), theme.ViewRefreshIcon(), nil)
	refresh.OnTapped = func() {
		if refresh.Disabled() || ctx.Err() != nil {
			return
		}
		if fetch == nil {
			setStatus(tr("News could not be loaded."))
			return
		}
		refresh.Disable()
		setStatus(tr("Loading news…"))
		go func() {
			articles, err := fetch(ctx)
			if ctx.Err() != nil {
				return
			}
			fyne.Do(func() {
				if ctx.Err() != nil {
					return
				}
				refresh.Enable()
				if err != nil {
					setStatus(tr("News could not be loaded."))
					return
				}
				clear(entries.Objects)
				entries.Objects = entries.Objects[:0]
				clear(previewEntries.Objects)
				previewEntries.Objects = previewEntries.Objects[:0]
				for i, article := range articles[:min(len(articles), 8)] {
					link := site
					link.Path += "/" + strconv.FormatInt(article.ID, 10)
					headline := widget.NewHyperlinkWithStyle(article.Title, &link, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
					headline.Wrapping = fyne.TextWrapWord
					var dateBuf [32]byte
					month := tr(article.Date.Month().String()[:3])
					dayMonth := append(article.Date.AppendFormat(dateBuf[:0], "2 "), month...)
					date := string(article.Date.AppendFormat(dayMonth, " 2006"))
					dateLabel := widget.NewLabel(date)
					dateLabel.Importance = widget.LowImportance
					row := container.New(layout.NewCustomPaddedVBoxLayout(4))
					if i == 0 {
						eyebrow := canvas.NewText(tr("LATEST POST"), hexColor(colorBlue))
						eyebrow.TextSize = 11
						eyebrow.TextStyle.Bold = true
						row.Add(container.NewBorder(nil, nil, container.NewCenter(eyebrow), flushText(dateLabel)))
						row.Add(flushText(headline))
					} else {
						row.Add(container.NewBorder(nil, nil, nil, flushText(dateLabel), flushText(headline)))
					}
					if article.Description != "" {
						description := widget.NewLabel(article.Description)
						description.Wrapping = fyne.TextWrapWord
						description.Importance = widget.LowImportance
						row.Add(flushText(description))
					}
					entries.Objects = append(entries.Objects, newsPostCard(row, i == 0))
					if i < 2 {
						compact := widget.NewHyperlinkWithStyle(article.Title, &link, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
						compact.Truncation = fyne.TextTruncateEllipsis
						shortDate := canvas.NewText(date[:len(dayMonth)], hexColor(colorMuted))
						shortDate.TextSize = 12
						previewEntries.Objects = append(previewEntries.Objects,
							container.NewBorder(nil, nil, nil, container.NewCenter(shortDate), flushText(compact)))
					}
				}
				entries.Refresh()
				scroll.ScrollToTop()
				if len(articles) == 0 {
					setStatus(tr("No news has been published."))
				} else {
					status.Hide()
					previewStatusRow.Hide()
				}
				previewEntries.Refresh()
				previewPanel.Refresh()
				previewChanged()
			})
		}()
	}
	header := container.NewBorder(nil, nil, nil, container.NewHBox(refresh, container.NewCenter(allNews)), container.NewHBox(title))
	posts := container.NewBorder(container.NewVBox(header, status), nil, nil, nil, scroll)
	timeline := newTimelineView(tr, time.Now())
	pages := [...]fyne.CanvasObject{posts, timeline}
	page := container.NewStack(pages[0])
	tabs := container.NewHBox()
	var underlines [len(pages)]*canvas.Rectangle
	accent := hexColor(colorBlue)
	selectSection = func(index int) {
		if index < 0 || index >= len(pages) {
			return
		}
		page.Objects[0] = pages[index]
		for j, line := range underlines {
			line.FillColor = color.Transparent
			if index == j {
				line.FillColor = accent
			}
			line.Refresh()
		}
		page.Refresh()
	}
	for i, name := range [...]string{tr("Latest posts"), tr("Timeline")} {
		tabButton := widget.NewButton(name, func() { selectSection(i) })
		tabButton.Importance = widget.LowImportance
		line := canvas.NewRectangle(color.Transparent)
		line.SetMinSize(fyne.NewSize(0, 3))
		underlines[i] = line
		tabs.Add(container.NewVBox(tabButton, line))
	}
	underlines[0].FillColor = accent
	tab = container.NewBorder(container.NewVBox(tabs, widget.NewSeparator()), nil, nil, nil, page)
	return tab, previewPanel, refresh.OnTapped
}

func newsPostCard(content fyne.CanvasObject, featured bool) fyne.CanvasObject {
	bg := canvas.NewRectangle(color.NRGBA{R: 12, G: 24, B: 38, A: 235})
	bg.StrokeColor = hexColor(colorBorder)
	bg.StrokeWidth = 1
	bg.CornerRadius = 8
	if !featured {
		return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(10, 10, 14, 14), content))
	}
	bg.FillColor = color.NRGBA{R: 20, G: 41, B: 64, A: 245}
	bg.StrokeColor = color.NRGBA{R: 145, G: 220, B: 255, A: 115}
	accent := canvas.NewRectangle(hexColor(colorBlue))
	accent.SetMinSize(fyne.NewSize(3, 16))
	accent.CornerRadius = 1.5
	inner := container.NewBorder(nil, nil, container.New(layout.NewCustomPaddedLayout(2, 2, 0, 10), accent), nil, content)
	return container.NewStack(bg, container.New(layout.NewCustomPaddedLayout(12, 12, 12, 14), inner))
}
