package views

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Style C: Tailscale / Vercel Swiss Editorial High-Contrast Minimalist Palette.
// Carefully balanced Light & Dark surfaces with crisp hairline borders and subtle depth shadows.
var (
	ColCanvas      = s.LightDark(s.Hex("#F8F9FA"), s.Hex("#09090B"))
	ColRail        = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#0D0D10"))
	ColCard        = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#121215"))
	ColSubtle      = s.LightDark(s.Hex("#F3F4F6"), s.Hex("#1A1A1F"))
	ColSubtleHover = s.LightDark(s.Hex("#E5E7EB"), s.Hex("#26262D"))
	ColHairline    = s.LightDark(s.Hex("#E4E4E7"), s.Hex("#27272A"))
	ColInk         = s.LightDark(s.Hex("#09090B"), s.Hex("#FAFAFA"))
	ColInkMuted    = s.LightDark(s.Hex("#52525B"), s.Hex("#A1A1AA"))
	ColInkFaint    = s.LightDark(s.Hex("#71717A"), s.Hex("#71717A"))

	// High-contrast monochrome primary CTA (Vercel signature)
	ColPrimaryBg    = s.LightDark(s.Hex("#09090B"), s.Hex("#FAFAFA"))
	ColPrimaryHover = s.LightDark(s.Hex("#27272A"), s.Hex("#E4E4E7"))
	ColPrimaryText  = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#09090B"))

	// Semantic status accents
	ColGreen   = s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))
	ColGreenBg = s.LightDark(s.Hex("#ECFDF5"), s.Hex("#064E3B"))
	ColAmber   = s.LightDark(s.Hex("#D97706"), s.Hex("#FBBF24"))
	ColAmberBg = s.LightDark(s.Hex("#FFFBEB"), s.Hex("#451A03"))
	ColRose    = s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171"))
	ColRoseBg  = s.LightDark(s.Hex("#FEF2F2"), s.Hex("#450A0A"))
	ColBlue    = s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
	ColBlueBg  = s.LightDark(s.Hex("#EFF6FF"), s.Hex("#172554"))

	CardShadow = s.BoxShadow{
		X: 0, Y: 1, Blur: 3, Spread: 0,
		Color: s.LightDark(s.RGBA(9, 9, 11, 0.05), s.RGBA(0, 0, 0, 0.35)),
	}
	BtnShadow = s.BoxShadow{
		X: 0, Y: 1, Blur: 2, Spread: 0,
		Color: s.LightDark(s.RGBA(9, 9, 11, 0.08), s.RGBA(0, 0, 0, 0.45)),
	}
)

// Core layout & typography styles
var (
	FillAll   = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	Canvas    = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(ColCanvas))
	PagePad   = s.Of(s.Width(s.Fill), s.Padding(26, 32), s.Gap(20))
	Card      = s.Of(s.Width(s.Fill), s.Padding(20, 22), s.Gap(14), s.Background(ColCard), s.BorderWidth(1), s.BorderColor(ColHairline), s.Radius(12), s.Shadow(CardShadow))
	CardTight = s.Of(s.Width(s.Fill), s.Background(ColCard), s.BorderWidth(1), s.BorderColor(ColHairline), s.Radius(12), s.Shadow(CardShadow))
	SubCard   = s.Of(s.Width(s.Fill), s.Padding(12, 14), s.Gap(6), s.Background(ColSubtle), s.Radius(8))

	RowGap6  = s.Of(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center))
	RowGap8  = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center))
	RowGap12 = s.Of(s.Direction(s.Horizontal), s.Gap(12), s.Align(s.Center))
	RowGap16 = s.Of(s.Direction(s.Horizontal), s.Gap(16), s.Align(s.Center))
	ColGap4  = s.Of(s.Gap(4))
	ColGap8  = s.Of(s.Gap(8))
	Grow1    = s.Grow(1)

	H1        = s.Of(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(ColInk))
	H2        = s.Of(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(ColInk))
	KPINum    = s.Of(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(ColInk))
	Body      = s.Of(s.FontSize(13), s.TextColor(ColInk))
	Muted     = s.Of(s.FontSize(12), s.TextColor(ColInkMuted))
	Faint     = s.Of(s.FontSize(11), s.TextColor(ColInkFaint))
	MonoSmall = s.Of(s.FontSize(12), s.Font("Consolas"), s.TextColor(ColInk))
	MonoMuted = s.Of(s.FontSize(11), s.Font("Consolas"), s.TextColor(ColInkMuted))

	HairlineDivider = s.Of(s.Width(s.Fill), s.Height(1), s.Background(ColHairline))

	// Base button styles for custom ButtonBase elements (zero clunky OS button chrome!)
	BtnPrimary = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(7),
		s.Padding(8, 15),
		s.Radius(8),
		s.Background(ColPrimaryBg),
		s.TextColor(ColPrimaryText),
		s.FontSize(13),
		s.FontWeight(s.Medium),
		s.BorderWidth(0),
		s.Shadow(BtnShadow),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColPrimaryHover)),
	)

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
		s.BorderColor(ColHairline),
		s.Shadow(CardShadow),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColSubtle)),
	)

	BtnSubtle = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(6, 11),
		s.Radius(8),
		s.Background(ColSubtle),
		s.TextColor(ColInk),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(0),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColSubtleHover)),
	)

	BtnChip = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(5),
		s.Padding(5, 11),
		s.Radius(999),
		s.Background(ColCard),
		s.TextColor(ColInk),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.BorderColor(ColHairline),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(ColSubtle)),
	)

	BtnDanger = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(6),
		s.Padding(7, 13),
		s.Radius(8),
		s.Background(ColRoseBg),
		s.TextColor(ColRose),
		s.FontSize(12),
		s.FontWeight(s.Semibold),
		s.BorderWidth(1),
		s.BorderColor(s.LightDark(s.Hex("#FECACA"), s.Hex("#7F1D1D"))),
		s.Cursor(s.CursorPointer),
	)

	ToastBanner = s.Of(
		s.Width(s.Fill),
		s.Padding(10, 14),
		s.Radius(10),
		s.Background(ColCard),
		s.BorderWidth(1),
		s.BorderColor(ColHairline),
		s.Shadow(CardShadow),
		s.TextColor(ColInk),
		s.FontSize(12),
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

// IconSquare renders a soft rounded icon container (used on KPI cards & Engine cards).
func IconSquare(icon *ui.SVG, bg, fg s.Color, size float32) {
	ui.Row().Style(
		s.Width(size),
		s.Height(size),
		s.Radius(9),
		s.Background(bg),
		s.Align(s.Center),
		s.Justify(s.Center),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(size * 0.52), s.Height(size * 0.52), s.TextColor(fg))
	})
}

// PillKind styles semantic capsule pills consistently across the whole app.
type PillKind int

const (
	PillNeutral PillKind = iota
	PillGreen
	PillAmber
	PillRose
	PillBlue
)

// Pill renders a crisp Swiss-style capsule tag with optional status dot.
func Pill(label string, kind PillKind, withDot bool) {
	var bg, fg s.Color
	switch kind {
	case PillGreen:
		bg, fg = ColGreenBg, ColGreen
	case PillAmber:
		bg, fg = ColAmberBg, ColAmber
	case PillRose:
		bg, fg = ColRoseBg, ColRose
	case PillBlue:
		bg, fg = ColBlueBg, ColBlue
	default:
		bg, fg = ColSubtle, ColInkMuted
	}
	ui.Row().Style(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.AlignSelf(s.Start),
		s.Gap(6),
		s.Padding(4, 10),
		s.Radius(999),
		s.Background(bg),
	).Children(func() {
		if withDot {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(999), s.Background(fg))
		}
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(fg))
	})
}

// SegmentedBar renders a clean high-contrast pill tab switcher (cleaner than raw OS tabs).
func SegmentedBar(selected *ui.Signal[int], labels ...string) {
	ui.Row().Style(
		s.Direction(s.Horizontal),
		s.Gap(4),
		s.Padding(3),
		s.Radius(10),
		s.Background(ColSubtle),
		s.BorderWidth(1),
		s.BorderColor(ColHairline),
	).Children(func() {
		for i, lbl := range labels {
			idx, text := i, lbl
			ui.ButtonBase().Label(text).Style(s.Dynamic(func() s.Attr {
				base := s.Of(
					s.Padding(6, 13),
					s.Radius(7),
					s.FontSize(12),
					s.Cursor(s.CursorPointer),
				)
				if selected.Get() == idx {
					return s.Of(base, s.Background(ColCard), s.TextColor(ColInk), s.FontWeight(s.Semibold), s.Shadow(CardShadow))
				}
				return s.Of(base, s.Background(s.Transparent), s.TextColor(ColInkMuted), s.FontWeight(s.Medium))
			})).OnClick(func() {
				selected.Set(idx)
			}).Children(func() {
				ui.Text(text)
			})
		}
	})
}

// PageHeader renders the signature Swiss editorial page header with optional right-side actions.
func PageHeader(title, subtitle string, right func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16)).Children(func() {
		ui.Column().Style(ColGap4, Grow1).Children(func() {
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

// SettingRow renders a clean horizontal left-label / right-control row inside a CardTight container.
func SettingRow(title, desc string, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(16), s.Align(s.Center)).Children(func() {
		ui.Column().Style(ColGap4, Grow1).Children(func() {
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(ColInk))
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

// DismissibleToast shows a sleek feedback banner with icon and close button.
func DismissibleToast(msg *ui.Signal[string]) {
	ui.Show(func() bool { return msg.Get() != "" }, func() {
		ui.Row().Style(ToastBanner, RowGap8).Children(func() {
			ui.Icon(IconActivity).Style(s.Width(14), s.Height(14), s.TextColor(ColInkMuted))
			ui.Text(msg).Style(s.FontSize(12), s.TextColor(ColInk), Grow1)
			ui.ButtonBase().Label("关闭提示").Style(s.Padding(3, 5), s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(ColSubtle))).OnClick(func() {
				msg.Set("")
			}).Children(func() {
				ui.Icon(IconX).Style(s.Width(13), s.Height(13), s.TextColor(ColInkMuted))
			})
		})
	})
}
