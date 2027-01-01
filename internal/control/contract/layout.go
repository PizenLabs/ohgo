package contract

import "regexp"

// layoutOutcomePattern names a rendered-geometry outcome: where a region sits,
// how much room it takes, and whether it shares space with another region.
//
// It is deliberately separate from visualAppearancePattern. A border, colour,
// or shadow is a surface property; "above", "full-width", and "its own
// dedicated space" are geometry. A read request may discuss a layout, so this
// vocabulary alone is advisory — the caller pairs it with a change frame
// before treating the request as a mutation.
var layoutOutcomePattern = regexp.MustCompile(`(?i)(?:\b(?:layout|spacing|space|position(?:ing|ed)?|placement|` +
	`above|below|beside|preceding|attached|detached|separated?|independent|stacked|aligned?|alignment|` +
	`centered?|full[\s-]?width|full[\s-]?viewport|viewport|content\s+(?:section|region|area)|` +
	`dedicated\s+(?:space|area|band|section)|own\s+(?:dedicated\s+)?(?:space|area|band|section))\b` +
	`|\b(?:screen|page|site|website|viewport)\s+edge\b|\bedge\s+of\s+(?:the\s+)?(?:screen|page|site|website|viewport)\b` +
	`|\b(?:stuck|glued|pinned|flush)\b[^.]{0,40}\bedge\b|\bsymmetric(?:al|ally)?\b|` +
	`\basymmetric(?:al|ally)?\b|\bmisalign(?:ed|ment)?\b|\boff[\s-]?center\b|` +
	`\buneven\b|\bmargins?\b|\bpadding\b)`)

// layoutSurfaceNoun matches a rendered container surface, singular or plural.
// The surface noun is required so a large diff or a small script stays an
// ordinary description; plurals appear in real reports ("adjust the panels").
const layoutSurfaceNoun = `(?:screens?|pages?|windows?|viewports?|canvases|canvas|panels?|cards?|dialogs?|modals?|drawers?|sidebars?|headers?|footers?|containers?|contents?|layouts?|ui|interfaces?|sections?|menus?|lists?|grids?|tables?|buttons?|images?|texts?|text|labels?|columns?|rows?|widths?|heights?)`

// layoutFitOutcome matches a rendered size, fit, or clipping outcome.
// overflow accepts the CSS shorthand in raw ("overflow-x") and normalized
// ("overflow x") form.
const layoutFitOutcome = `(?:too\s+(?:small|big|large|narrow|wide|short|tall)|(?:a\s+bit\s+|still\s+|slightly\s+)?(?:small|tiny|big|large|cramped|cropped|clipped|truncated|squished|cut\s+off|overflow(?:ing|s|[\s-]?[xy])?|scroll(?:s|ing)?|fit(?:s|ting)?|bigger|larger|smaller|wider|taller|shorter|roomier)|(?:is|are)\s+being\s+(?:cut\s+off|clipped|truncated|cropped))`

// layoutSizingVerb matches a sizing change on a rendered surface.
const layoutSizingVerb = `(?:expand|enlarge|resize|widen|narrow|shrink|grow|increase|reduce|decrease|adjust|tweak|rescale)`

// layoutFitPattern names a rendered size or fit outcome: a surface too small
// for its content, content clipped by its container, or an explicit sizing
// change to a rendered surface ("expand the game screen").
//
// Like layoutOutcomePattern this vocabulary is advisory; the mutation
// classifier pairs it with a change frame.
var layoutFitPattern = regexp.MustCompile(`(?i)(?:` +
	`\b` + layoutSurfaceNoun + `\b[^.]{0,60}\b` + layoutFitOutcome + `\b` +
	`|\b(?:cut\s+off|clipped|truncated|overflow(?:ing|s)?|cramped|cropped|scroll(?:s|ing))\b[^.]{0,60}\b` + layoutSurfaceNoun + `\b` +
	`|\b` + layoutSizingVerb + `\b[^.]{0,40}\b` + layoutSurfaceNoun + `\b` +
	`)`)

// layoutSurfaceHan matches rendered surfaces in Han text. Han scripts do not
// separate words with whitespace, so head-token matching cannot see either the
// verb or the noun; the sizing vocabulary is matched as contiguous text.
const layoutSurfaceHan = `(?:屏幕|画面|界面|页面|窗口|画布|面板|卡片|布局|容器|侧边栏|菜单|列表|表格|内容|尺寸|大小|宽度|高度)`

// layoutFitHanPattern names the same rendered fit outcome in Han text:
// "内容被裁切", "画面太小".
var layoutFitHanPattern = regexp.MustCompile(`(?:` + layoutSurfaceHan + `[^。；，]{0,20}?(?:太小|太大|过小|过大|有点小|有点大|不够大|不够宽|裁切|截断|溢出|拥挤|超出|被切|放不下)|(?:裁切|截断|溢出|拥挤|超出)[^。；，]{0,20}?` + layoutSurfaceHan + `)`)

// layoutSizingHanPattern names an explicit sizing change on a rendered
// surface in Han text: "调整游戏界面", "扩大窗口".
var layoutSizingHanPattern = regexp.MustCompile(`(?:调整|扩大|放大|增大|缩小|加宽|调宽|调大|调小|拉宽|重排)[^。；，]{0,20}?` + layoutSurfaceHan)

// LayoutOutcome names a rendered geometry effect the request asks for.
type LayoutOutcome string

// Rendered layout outcomes that need a measured proof, not just a passing
// behavioral check.
const (
	// LayoutGrow asks for a rendered surface to expand in size.
	LayoutGrow LayoutOutcome = "grow"
	// LayoutShrink asks for a rendered surface to reduce in size.
	LayoutShrink LayoutOutcome = "shrink"
	// LayoutFit asks for content to stay inside its container or viewport
	// without being clipped, cropped, or overflowing.
	LayoutFit LayoutOutcome = "fit"
)

var layoutGrowWords = regexp.MustCompile(`(?i)\b(?:too\s+(?:small|narrow|short)|a\s+bit\s+small|small|tiny|expand(?:s|ed|ing)?|enlarg(?:e|es|ed|ing)|widen(?:s|ed|ing)?|wider|bigger|larger|taller|grow(?:s|ing)?|increas(?:e|es|ed|ing)|roomier)\b`)

var layoutShrinkWords = regexp.MustCompile(`(?i)\b(?:too\s+(?:big|large|wide|tall)|shrink(?:s|ing)?|reduc(?:e|es|ed|ing)|decreas(?:e|es|ed|ing)|smaller|narrower|shorter|compact(?:er)?)\b`)

var layoutFitWords = regexp.MustCompile(`(?i)\b(?:cut[\s-]?off|clipped|clipping|cropped|truncated|overflow(?:ing|s|ed|[\s-]?[xy])?|cramped|squished|squeezed|fits?|fitting|contained|containment)\b`)

var layoutGrowHanPattern = regexp.MustCompile(`(?:扩大|放大|增大|加宽|调宽|调大|拉宽|太小|过小|有点小|不够大|不够宽)`)

var layoutShrinkHanPattern = regexp.MustCompile(`(?:缩小|调小|太大|过大|有点大|太宽|太高)`)

// DeriveLayoutOutcomes extracts the rendered layout effects a request names.
// The caller gates it on a layout mutation request, so describing words stay
// the only signal.
func DeriveLayoutOutcomes(text string) []LayoutOutcome {
	var out []LayoutOutcome
	if layoutGrowWords.MatchString(text) || layoutGrowHanPattern.MatchString(text) {
		out = append(out, LayoutGrow)
	}
	if layoutShrinkWords.MatchString(text) || layoutShrinkHanPattern.MatchString(text) {
		out = append(out, LayoutShrink)
	}
	if layoutFitWords.MatchString(text) || layoutFitHanPattern.MatchString(text) {
		out = append(out, LayoutFit)
	}
	return out
}

// LayoutObjective reports whether the request names a rendered layout outcome.
//
// It is advisory, not a completion requirement: a request can describe or ask
// about a layout without asking to change it. The mutation classifier pairs
// this vocabulary with an explicit change frame; an explicit visual
// verification remains the narrow case that makes rendered evidence mandatory.
func LayoutObjective(text string) bool {
	return layoutOutcomePattern.MatchString(text) || layoutFitPattern.MatchString(text) ||
		layoutFitHanPattern.MatchString(text) || layoutSizingHanPattern.MatchString(text)
}

// layoutCodeSubject names a source-code subject rather than a rendered page.
// "Move the layout package" is a repository change, but it is not a rendered
// geometry outcome; demanding a browser observation would make a correct
// refactor incomplete.
var layoutCodeSubjectPattern = regexp.MustCompile(
	`(?i)\b(?:module|package|function|struct|class|directory|file|source|codebase|repository|repo|code)\b`)

// RenderedLayoutObjective reports whether the request names a layout of a
// rendered surface. It is the narrow form that can require a live geometry
// observation; the plain LayoutObjective vocabulary also appears in source-code
// subjects.
func RenderedLayoutObjective(text string) bool {
	return LayoutObjective(text) && !layoutCodeSubjectPattern.MatchString(text)
}
