package views

import (
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Clean Paper & Mist: Restrained, flat, airy Light Card Design System.
// 92% calm neutrals + a single restrained blue accent; zero decorative gradients.
var (
	// Clean layered neutral surfaces
	ColCanvas      = s.LightDark(s.Hex("#F5F6F8"), s.Hex("#0C0F14"))
	ColRail        = s.LightDark(s.Hex("#FAFBFD"), s.Hex("#11151C"))
	ColTopbar      = s.LightDark(s.Hex("#FAFBFD"), s.Hex("#11151C"))
	ColCard        = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#161B24"))
	ColCardHover   = s.LightDark(s.Hex("#FAFAFB"), s.Hex("#1B222E"))
	ColSubtle      = s.LightDark(s.Hex("#F2F4F7"), s.Hex("#1F2633"))
	ColSubtleHover = s.LightDark(s.Hex("#E5E7EB"), s.Hex("#283142"))
	ColInput       = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#11151C"))
	ColHairline    = s.LightDark(s.RGBA(17, 24, 39, 0.075), s.RGBA(255, 255, 255, 0.08))
	ColBorderSoft  = s.LightDark(s.Hex("#E5E7EB"), s.Hex("#262F3F"))
	ColBorderInput = s.LightDark(s.Hex("#D1D5DB"), s.Hex("#374151"))

	// Crisp neutral slate ink hierarchy
	ColInk          = s.LightDark(s.Hex("#111827"), s.Hex("#F3F4F6"))
	ColInkSecondary = s.LightDark(s.Hex("#374151"), s.Hex("#D1D5DB"))
	ColInkMuted     = s.LightDark(s.Hex("#6B7280"), s.Hex("#9CA3AF"))
	ColInkFaint     = s.LightDark(s.Hex("#9CA3AF"), s.Hex("#6B7280"))

	// Single restrained calm blue accent (macOS / Tailscale tone)
	ColAccent       = s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
	ColAccentHover  = s.LightDark(s.Hex("#1D4ED8"), s.Hex("#93C5FD"))
	ColAccentPress  = s.LightDark(s.Hex("#1E40AF"), s.Hex("#3B82F6"))
	ColAccentText   = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#0B1120"))
	ColAccentSoft   = s.LightDark(s.Hex("#E8F0FE"), s.RGBA(96, 165, 250, 0.16))
	ColAccentMist   = s.LightDark(s.Hex("#F4F8FF"), s.RGBA(96, 165, 250, 0.10))
	ColAccentBorder = s.LightDark(s.Hex("#D4E4FC"), s.RGBA(96, 165, 250, 0.28))

	ColPrimaryBg    = ColAccent
	ColPrimaryHover = ColAccentHover
	ColPrimaryText  = ColAccentText

	// Quiet semantic colors — used sparingly for status dots and genuine alerts only
	ColGreen       = s.LightDark(s.Hex("#16A34A"), s.Hex("#4ADE80"))
	ColGreenBg     = s.LightDark(s.Hex("#F0FDF4"), s.RGBA(74, 222, 128, 0.12))
	ColGreenBorder = s.LightDark(s.Hex("#DCFCE7"), s.RGBA(74, 222, 128, 0.24))

	ColAmber       = s.LightDark(s.Hex("#D97706"), s.Hex("#FBBF24"))
	ColAmberBg     = s.LightDark(s.Hex("#FFFBEB"), s.RGBA(251, 191, 36, 0.12))
	ColAmberBorder = s.LightDark(s.Hex("#FEF3C7"), s.RGBA(251, 191, 36, 0.24))

	ColRose       = s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171"))
	ColRoseBg     = s.LightDark(s.Hex("#FEF2F2"), s.RGBA(248, 113, 113, 0.12))
	ColRoseBorder = s.LightDark(s.Hex("#FEE2E2"), s.RGBA(248, 113, 113, 0.24))

	ColBlue       = ColAccent
	ColBlueBg     = ColAccentMist
	ColBlueBorder = ColAccentBorder

	// Neutral icon container tokens (replaces multi-color rainbow squares)
	ColIconBg = ColSubtle
	ColIconFg = ColInkSecondary

	// Whisper-soft neutral shadows
	CardShadow = s.BoxShadow{
		X: 0, Y: 1, Blur: 4, Spread: 0,
		Color: s.LightDark(s.RGBA(17, 24, 39, 0.04), s.RGBA(0, 0, 0, 0.28)),
	}
	CardShadowSubtle = s.BoxShadow{
		X: 0, Y: 1, Blur: 2, Spread: 0,
		Color: s.LightDark(s.RGBA(17, 24, 39, 0.03), s.RGBA(0, 0, 0, 0.20)),
	}
	BtnShadow = s.BoxShadow{
		X: 0, Y: 1, Blur: 2, Spread: 0,
		Color: s.LightDark(s.RGBA(17, 24, 39, 0.08), s.RGBA(0, 0, 0, 0.35)),
	}
	FloatShadow = s.BoxShadow{
		X: 0, Y: 10, Blur: 26, Spread: -4,
		Color: s.LightDark(s.RGBA(17, 24, 39, 0.12), s.RGBA(0, 0, 0, 0.50)),
	}
)

// BuildTheme returns the customized MyGo Theme for light or dark appearance so built-in
// widgets (TextInput, SearchField, Select, NumberInput, Scrollbar, Tooltip) match seamlessly.
func BuildTheme(dark bool) *ui.Theme {
	var t *ui.Theme
	if dark {
		t = ui.DarkTheme()
		t.Background = s.Hex("#0C0F14")
		t.Surface = s.Hex("#11151C")
		t.SurfaceHover = s.Hex("#1B222E")
		t.SurfacePressed = s.Hex("#242D3D")
		t.Border = s.Hex("#2A3342")
		t.BorderStrong = s.Hex("#4B5563")
		t.Text = s.Hex("#F3F4F6")
		t.TextMuted = s.Hex("#9CA3AF")
		t.Accent = s.Hex("#60A5FA")
		t.AccentHover = s.Hex("#93C5FD")
		t.AccentPressed = s.Hex("#3B82F6")
		t.AccentText = s.Hex("#0B1120")
		t.Danger = s.Hex("#F87171")
		t.Warning = s.Hex("#FBBF24")
		t.Success = s.Hex("#4ADE80")
		t.Focus = s.RGBA(96, 165, 250, 0.50)
		t.Selection = s.RGBA(96, 165, 250, 0.22)
		t.Inverse = s.Hex("#F3F4F6")
		t.InverseText = s.Hex("#111827")
		t.Scrollbar = s.RGBA(156, 163, 175, 0.26)
		t.ScrollbarStyle = ui.ScrollbarStyle{
			TrackWidth: 10, ThumbWidth: 5, Radius: 99, MinLength: 28,
			Thumb:  s.RGBA(156, 163, 175, 0.26),
			Hover:  s.RGBA(156, 163, 175, 0.45),
			Active: s.RGBA(156, 163, 175, 0.65),
		}
	} else {
		t = ui.LightTheme()
		t.Background = s.Hex("#F5F6F8")
		t.Surface = s.Hex("#FFFFFF")
		t.SurfaceHover = s.Hex("#F9FAFB")
		t.SurfacePressed = s.Hex("#F3F4F6")
		t.Border = s.Hex("#D1D5DB")
		t.BorderStrong = s.Hex("#9CA3AF")
		t.Text = s.Hex("#111827")
		t.TextMuted = s.Hex("#6B7280")
		t.Accent = s.Hex("#2563EB")
		t.AccentHover = s.Hex("#1D4ED8")
		t.AccentPressed = s.Hex("#1E40AF")
		t.AccentText = s.Hex("#FFFFFF")
		t.Danger = s.Hex("#DC2626")
		t.Warning = s.Hex("#D97706")
		t.Success = s.Hex("#16A34A")
		t.Focus = s.RGBA(37, 99, 235, 0.35)
		t.Selection = s.RGBA(37, 99, 235, 0.16)
		t.Inverse = s.Hex("#111827")
		t.InverseText = s.Hex("#F9FAFB")
		t.Scrollbar = s.RGBA(107, 114, 128, 0.24)
		t.ScrollbarStyle = ui.ScrollbarStyle{
			TrackWidth: 10, ThumbWidth: 5, Radius: 99, MinLength: 28,
			Thumb:  s.RGBA(107, 114, 128, 0.24),
			Hover:  s.RGBA(107, 114, 128, 0.42),
			Active: s.RGBA(107, 114, 128, 0.60),
		}
	}
	t.Radius = 8
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	t.TooltipDelay = 320 * time.Millisecond
	t.DisabledOpacity = 0.55
	return t
}

// NavActions provides cross-page navigation and app-level helpers to child views.
type NavActions struct {
	GoToOverview func()
	GoToEngines  func()
	GoToModels   func()
	GoToSettings func()
	GoToLogs     func(filterQuery string)
	OpenWizard   func()
	SetTheme     func(mode string)
	ThemeSignal  *ui.Signal[string]
	Notify       func(kind ToastKind, title string, desc ...string)
}

func (n *NavActions) GoEngines() {
	if n != nil && n.GoToEngines != nil {
		n.GoToEngines()
	}
}

func (n *NavActions) GoModels() {
	if n != nil && n.GoToModels != nil {
		n.GoToModels()
	}
}

func (n *NavActions) GoLogs(query string) {
	if n != nil && n.GoToLogs != nil {
		n.GoToLogs(query)
	}
}

func (n *NavActions) Wizard() {
	if n != nil && n.OpenWizard != nil {
		n.OpenWizard()
	}
}

func (n *NavActions) ChangeTheme(mode string) {
	if n != nil && n.SetTheme != nil {
		n.SetTheme(mode)
	}
}

func (n *NavActions) Toast(kind ToastKind, title string, desc ...string) {
	if n != nil && n.Notify != nil {
		n.Notify(kind, title, desc...)
		return
	}
	ShowToast(kind, title, desc...)
}

// ToastKind controls the semantic accent color and icon of floating toasts.
type ToastKind string

const (
	ToastInfo    ToastKind = "info"
	ToastSuccess ToastKind = "success"
	ToastWarning ToastKind = "warning"
	ToastError   ToastKind = "error"
)

// ShowToast displays a floating auto-dismissing toast via MyGo's native toast layer.
func ShowToast(kind ToastKind, title string, desc ...string) {
	ctx := ui.Current()
	if ctx == nil || title == "" {
		return
	}
	d := ""
	if len(desc) > 0 {
		d = desc[0]
	}
	timeout := 3200 * time.Millisecond
	if kind == ToastError {
		timeout = 5500 * time.Millisecond
	}
	ctx.AddToast(ui.Toast{
		Title:       title,
		Description: d,
		Type:        string(kind),
		Timeout:     timeout,
	})
}

// MountToastViewport registers the clean floating toast stack in the bottom-right corner.
func MountToastViewport() {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(
			s.Position(s.Absolute),
			s.Bottom(20),
			s.Right(24),
			s.Gap(8),
			s.Width(360),
			s.ZIndex(900),
		)
	}, func(t ui.ToastParts) {
		var ic *ui.SVG
		var icCol s.Color
		switch ToastKind(t.Type) {
		case ToastSuccess:
			ic, icCol = IconCheckCircle, ColGreen
		case ToastWarning:
			ic, icCol = IconAlertCircle, ColAmber
		case ToastError:
			ic, icCol = IconAlertCircle, ColRose
		default:
			ic, icCol = IconInfo, ColInkMuted
		}
		t.Root.Style(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(10),
			s.Width(s.Fill),
			s.Padding(12, 14),
			s.Radius(12),
			s.Background(ColCard),
			s.BorderWidth(1),
			s.BorderColor(ColBorderSoft),
			s.Shadow(FloatShadow),
		)
		ui.Icon(ic).Style(s.Width(16), s.Height(16), s.TextColor(icCol))
		ui.Column().Style(s.Gap(2), Grow1).Children(func() {
			ui.Text(t.Title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(ColInk))
			if t.Description != "" {
				ui.Text(t.Description).Style(s.FontSize(11), s.TextColor(ColInkMuted))
			}
		})
		t.CloseButton().Style(
			s.Padding(4), s.Radius(6),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(ColSubtle)),
		).Children(func() {
			ui.Icon(IconX).Style(s.Width(13), s.Height(13), s.TextColor(ColInkMuted))
		})
	})
}

// Core layout, surface, typography, and interactive button styles
var (
	FillAll   = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	Canvas    = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(ColCanvas))
	PagePad   = s.Of(s.Width(s.Fill), s.Padding(20, 28, 28, 28), s.Gap(18))
	Card      = s.Of(s.Width(s.Fill), s.Padding(18, 20), s.Gap(14), s.Background(ColCard), s.BorderWidth(1), s.BorderColor(ColHairline), s.Radius(12), s.Shadow(CardShadow))
	CardTight = s.Of(s.Width(s.Fill), s.Background(ColCard), s.BorderWidth(1), s.BorderColor(ColHairline), s.Radius(12), s.Shadow(CardShadow))
	SubCard   = s.Of(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Background(ColSubtle), s.Radius(9))

	RowGap6  = s.Of(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center))
	RowGap8  = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center))
	RowGap10 = s.Of(s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center))
	RowGap12 = s.Of(s.Direction(s.Horizontal), s.Gap(12), s.Align(s.Center))
	RowGap16 = s.Of(s.Direction(s.Horizontal), s.Gap(16), s.Align(s.Center))
	ColGap2  = s.Of(s.Gap(2))
	ColGap4  = s.Of(s.Gap(4))
	ColGap8  = s.Of(s.Gap(8))
	ColGap12 = s.Of(s.Gap(12))
	Grow1    = s.Grow(1)

	Tabular   = s.FontFeatures("tnum")
	H1        = s.Of(s.FontSize(20), s.FontWeight(s.Bold), s.TextColor(ColInk))
	H2        = s.Of(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(ColInk))
	KPINum    = s.Of(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(ColInk), Tabular)
	Body      = s.Of(s.FontSize(13), s.TextColor(ColInk))
	BodyMed   = s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(ColInk))
	Muted     = s.Of(s.FontSize(12), s.TextColor(ColInkMuted))
	Faint     = s.Of(s.FontSize(11), s.TextColor(ColInkFaint))
	MonoSmall = s.Of(s.FontSize(12), s.Font("Consolas"), s.TextColor(ColInk), Tabular)
	MonoMuted = s.Of(s.FontSize(11), s.Font("Consolas"), s.TextColor(ColInkMuted), Tabular)

	HairlineDivider = s.Of(s.Width(s.Fill), s.Height(1), s.Background(ColHairline))

	// Primary CTA — single restrained blue accent
	BtnPrimary = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(7),
		s.Padding(8, 15),
		s.Radius(8),
		s.Background(ColAccent),
		s.TextColor(ColAccentText),
		s.FontSize(13),
		s.FontWeight(s.Medium),
		s.BorderWidth(0),
		s.Shadow(BtnShadow),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColAccentHover)),
		s.Pressed(s.Background(ColAccentPress), s.Scale(0.98)),
	)

	// Secondary clean button (soft neutral surface, subtle blue hover)
	BtnSoftAccent = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(7, 13),
		s.Radius(8),
		s.Background(ColCard),
		s.TextColor(ColAccent),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.BorderColor(ColBorderSoft),
		s.Shadow(CardShadowSubtle),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColAccentMist), s.BorderColor(ColAccentBorder)),
		s.Pressed(s.Scale(0.98)),
	)

	// Crisp elevated white ghost button
	BtnGhost = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(7, 13),
		s.Radius(8),
		s.Background(ColCard),
		s.TextColor(ColInk),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.BorderColor(ColBorderSoft),
		s.Shadow(CardShadowSubtle),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColSubtle), s.BorderColor(ColBorderInput)),
		s.Pressed(s.Background(ColSubtleHover), s.Scale(0.98)),
	)

	// Soft neutral subtle button
	BtnSubtle = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(6, 11),
		s.Radius(8),
		s.Background(ColSubtle),
		s.TextColor(ColInkSecondary),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(0),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColSubtleHover), s.TextColor(ColInk)),
		s.Pressed(s.Scale(0.98)),
	)

	// Clean neutral pill chip
	BtnChip = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(5),
		s.Padding(5, 11),
		s.Radius(999),
		s.Background(ColCard),
		s.TextColor(ColInkSecondary),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.BorderColor(ColBorderSoft),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColSubtle), s.TextColor(ColInk)),
		s.Pressed(s.Scale(0.97)),
	)

	// Quiet danger button (clean white surface + rose text; red tint only on hover)
	BtnDanger = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(7, 12),
		s.Radius(8),
		s.Background(ColCard),
		s.TextColor(ColRose),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.BorderColor(ColBorderSoft),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColRoseBg), s.BorderColor(ColRoseBorder)),
		s.Pressed(s.Scale(0.98)),
	)

	// Solid rose destructive confirm button (used only inside confirm modals)
	BtnDangerSolid = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(8, 15),
		s.Radius(8),
		s.Background(ColRose),
		s.TextColor(s.Hex("#FFFFFF")),
		s.FontSize(13),
		s.FontWeight(s.Medium),
		s.BorderWidth(0),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.LightDark(s.Hex("#B91C1C"), s.Hex("#EF4444")))),
		s.Pressed(s.Scale(0.98)),
	)

	// Quiet amber button
	BtnAmber = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(7, 12),
		s.Radius(8),
		s.Background(ColCard),
		s.TextColor(ColAmber),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.BorderColor(ColBorderSoft),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColAmberBg), s.BorderColor(ColAmberBorder)),
		s.Pressed(s.Scale(0.98)),
	)
)

// IconBtn renders a crisp custom-styled ButtonBase with a vector SVG icon + label.
func IconBtn(icon *ui.SVG, label string, btnStyle s.Attr, onClick func()) ui.Element {
	return ui.ButtonBase().Label(label).Style(btnStyle).OnClick(onClick).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14))
		}
		if label != "" {
			ui.Text(label)
		}
	})
}

// IconBtnDynamic renders a custom ButtonBase whose icon & label update reactively.
func IconBtnDynamic(icon func() *ui.SVG, label func() string, btnStyle s.Attr, onClick func()) ui.Element {
	return ui.ButtonBase().Style(btnStyle).OnClick(onClick).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14))
		}
		ui.Text(label)
	})
}

// CopyBtn renders a copy button with instant in-place checkmark feedback.
func CopyBtn(icon *ui.SVG, label, tip string, baseStyle s.Attr, getText func() string, toastTitle string) ui.Element {
	copied := ui.NewSignal(false)
	var cancelTimer func()
	btn := ui.ButtonBase().
		Label(label).
		Style(s.Dynamic(func() s.Attr {
			if copied.Get() {
				return s.Of(
					baseStyle,
					s.Background(ColGreenBg),
					s.BorderWidth(1),
					s.BorderColor(ColGreenBorder),
					s.TextColor(ColGreen),
				)
			}
			return baseStyle
		})).
		OnClick(func() {
			text := getText()
			if text == "" {
				return
			}
			mygo.Clipboard.WriteText(text)
			copied.Set(true)
			if toastTitle != "" {
				ShowToast(ToastSuccess, toastTitle)
			}
			if cancelTimer != nil {
				cancelTimer()
			}
			if ctx := ui.Current(); ctx != nil {
				cancelTimer = ctx.After(1600*time.Millisecond, func() {
					copied.Set(false)
				})
			}
		}).
		Children(func() {
			ui.Icon(func() *ui.SVG {
				if copied.Get() {
					return IconCheck
				}
				if icon != nil {
					return icon
				}
				return IconCopy
			}).Style(s.Width(13), s.Height(13))
			if label != "" {
				ui.Text(func() string {
					if copied.Get() {
						return "已复制"
					}
					return label
				})
			}
		})
	if tip != "" {
		btn.Tooltip(tip)
	}
	return btn
}

// IconSquare renders a clean neutral rounded icon container.
func IconSquare(icon *ui.SVG, bg, fg s.Color, size float32) {
	ui.Row().Style(
		s.Width(size),
		s.Height(size),
		s.Radius(10),
		s.Background(bg),
		s.Align(s.Center),
		s.Justify(s.Center),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(size*0.50), s.Height(size*0.50), s.TextColor(fg))
	})
}

// BrandMark renders the crisp monochrome Tide Node emblem (zero gradient).
func BrandMark(size float32) {
	ui.Row().Style(
		s.Width(size),
		s.Height(size),
		s.Radius(size*0.28),
		s.Background(s.LightDark(s.Hex("#18181B"), s.Hex("#F4F4F5"))),
		s.Align(s.Center),
		s.Justify(s.Center),
	).Children(func() {
		ui.Icon(IconWave).Style(
			s.Width(size*0.56),
			s.Height(size*0.56),
			s.TextColor(s.LightDark(s.Hex("#FFFFFF"), s.Hex("#18181B"))),
		)
	})
}

// MetricBar renders a clean solid rounded progress bar (zero gradient).
func MetricBar(ratio func() float64, height float32) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(height),
		s.Radius(999),
		s.Background(ColSubtle),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Box().Style(s.Dynamic(func() s.Attr {
			r := ratio()
			if r < 0 {
				r = 0
			}
			if r > 1 {
				r = 1
			}
			pct := float32(r * 100)
			fill := ColAccent
			switch {
			case r >= 0.90:
				fill = ColRose
			case r >= 0.75:
				fill = ColAmber
			}
			return s.Of(
				s.Width(s.Percent(pct)),
				s.Height(s.Fill),
				s.Radius(999),
				s.Background(fill),
			)
		}))
	})
}

// StyledSwitch renders a clean pill switch with optional change callback (skips initial mount).
func StyledSwitch(on *ui.Signal[bool], label string, onChange func(bool)) ui.Element {
	if onChange != nil {
		first := true
		ui.Watch(on.Get, func(v, prev bool) {
			if first {
				first = false
				return
			}
			if v != prev {
				onChange(v)
			}
		})
	}
	return ui.SwitchBase(on).
		Label(label).
		Style(s.Dynamic(func() s.Attr {
			bg := ColBorderInput
			if on.Get() {
				bg = ColAccent
			}
			return s.Of(
				s.Width(38),
				s.Height(21),
				s.Padding(2),
				s.Radius(999),
				s.Background(bg),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Justify(func() s.Alignment {
					if on.Get() {
						return s.End
					}
					return s.Start
				}()),
			)
		})).
		Children(func() {
			ui.Box().Style(
				s.Width(17),
				s.Height(17),
				s.Radius(999),
				s.Background(s.Hex("#FFFFFF")),
				s.Shadow(CardShadowSubtle),
			)
		})
}

// StyledCheckboxCard renders a clean selectable card used in the Onboarding Wizard.
func StyledCheckboxCard(checked *ui.Signal[bool], icon *ui.SVG, bg, fg s.Color, title, desc, tag string) {
	ui.CheckboxBase(checked).
		Label(title).
		Style(s.Dynamic(func() s.Attr {
			base := s.Of(
				s.Width(s.Fill),
				s.Padding(12, 14),
				s.Gap(12),
				s.Radius(11),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.BorderWidth(1),
			)
			if checked.Get() {
				return s.Of(base, s.Background(ColAccentMist), s.BorderColor(ColAccentBorder))
			}
			return s.Of(base, s.Background(ColCard), s.BorderColor(ColHairline), s.Hover(s.Background(ColSubtle)))
		})).
		Children(func() {
			IconSquare(icon, ColIconBg, ColIconFg, 34)
			ui.Column().Style(ColGap2, Grow1).Children(func() {
				ui.Row().Style(RowGap8).Children(func() {
					ui.Text(title).Style(BodyMed)
					if tag != "" {
						Pill(tag, PillNeutral, false)
					}
				})
				ui.Text(desc).Style(Muted)
			})
			ui.Row().Style(s.Dynamic(func() s.Attr {
				base := s.Of(
					s.Width(19), s.Height(19), s.Radius(6),
					s.Align(s.Center), s.Justify(s.Center),
					s.BorderWidth(1.5),
				)
				if checked.Get() {
					return s.Of(base, s.Background(ColAccent), s.BorderColor(ColAccent))
				}
				return s.Of(base, s.Background(ColCard), s.BorderColor(ColBorderInput))
			})).Children(func() {
				ui.Show(checked, func() {
					ui.Icon(IconCheck).Style(s.Width(12), s.Height(12), s.TextColor(s.Hex("#FFFFFF")))
				})
			})
		})
}

// PillKind styles quiet semantic capsule pills consistently across the whole app.
type PillKind int

const (
	PillNeutral PillKind = iota
	PillGreen
	PillAmber
	PillRose
	PillBlue
	PillAccent
)

// Pill renders a restrained borderless capsule tag; semantic color lives cleanly on the dot/text.
func Pill(label string, kind PillKind, withDot bool) {
	bg := ColSubtle
	fg := ColInkSecondary
	dot := ColInkMuted
	switch kind {
	case PillGreen:
		bg, fg, dot = ColGreenBg, ColGreen, ColGreen
	case PillAmber:
		bg, fg, dot = ColAmberBg, ColAmber, ColAmber
	case PillRose:
		bg, fg, dot = ColRoseBg, ColRose, ColRose
	case PillBlue, PillAccent:
		bg, fg, dot = ColAccentMist, ColAccent, ColAccent
	default:
		bg, fg, dot = ColSubtle, ColInkMuted, ColInkFaint
	}
	ui.Row().Style(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.AlignSelf(s.Start),
		s.Gap(5),
		s.Padding(3, 9),
		s.Radius(999),
		s.Background(bg),
	).Children(func() {
		if withDot {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(999), s.Background(dot))
		}
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg))
	})
}

// SegmentedBar renders a soft recessed pill switcher with crisp white active thumb.
func SegmentedBar(selected *ui.Signal[int], labels ...string) {
	ui.Row().Style(
		s.Direction(s.Horizontal),
		s.Gap(2),
		s.Padding(3),
		s.Radius(10),
		s.Background(ColSubtle),
	).Children(func() {
		for i, lbl := range labels {
			idx, text := i, lbl
			ui.ButtonBase().Label(text).Style(s.Dynamic(func() s.Attr {
				base := s.Of(
					s.Padding(5, 13),
					s.Radius(7),
					s.FontSize(12),
					s.Cursor(s.CursorPointer),
				)
				if selected.Get() == idx {
					return s.Of(base, s.Background(ColCard), s.TextColor(ColInk), s.FontWeight(s.Semibold), s.Shadow(CardShadowSubtle))
				}
				return s.Of(base, s.Background(s.Transparent), s.TextColor(ColInkMuted), s.FontWeight(s.Medium), s.Hover(s.TextColor(ColInk)))
			})).OnClick(func() {
				selected.Set(idx)
			}).Children(func() {
				ui.Text(text)
			})
		}
	})
}

// PageHeader renders a balanced page title + subtitle + right-side toolbar.
func PageHeader(title, subtitle string, right func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16)).Children(func() {
		ui.Column().Style(ColGap2, Grow1).Children(func() {
			ui.Text(title).Style(H1)
			if subtitle != "" {
				ui.Text(subtitle).Style(Muted)
			}
		})
		if right != nil {
			ui.Row().Style(RowGap8).Children(right)
		}
	})
}

// SectionHeader renders a clean card-group heading with optional right caption/controls.
func SectionHeader(title, desc string, right func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Column().Style(ColGap2, Grow1).Children(func() {
			ui.Text(title).Style(H2)
			if desc != "" {
				ui.Text(desc).Style(Faint)
			}
		})
		if right != nil {
			ui.Row().Style(RowGap8).Children(right)
		}
	})
}

// SettingRow renders a clean horizontal left-label / right-control row inside a CardTight container.
func SettingRow(title, desc string, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(13, 18), s.Gap(16), s.Align(s.Center)).Children(func() {
		ui.Column().Style(ColGap2, Grow1).Children(func() {
			ui.Text(title).Style(BodyMed)
			if desc != "" {
				ui.Text(desc).Style(Muted)
			}
		})
		if control != nil {
			ui.Row().Style(RowGap8).Children(control)
		}
	})
}

// RowDivider renders a 1px hairline separator inside grouped cards.
func RowDivider() {
	ui.Box().Style(HairlineDivider)
}

// EmptyStateCard renders an airy centered empty-state block with icon and optional action.
func EmptyStateCard(icon *ui.SVG, title, desc string, action func()) {
	ui.Column().Style(Card, s.Align(s.Center), s.Padding(36, 24), s.Gap(10)).Children(func() {
		IconSquare(icon, ColIconBg, ColIconFg, 42)
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(ColInk))
		if desc != "" {
			ui.Text(desc).Style(Muted)
		}
		if action != nil {
			ui.Row().Style(RowGap8, s.Padding(4, 0, 0, 0)).Children(action)
		}
	})
}
