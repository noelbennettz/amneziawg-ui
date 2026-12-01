package style

import "fyne.io/fyne/v2"

// serverSVG is the avatar glyph of a server card: a two-bay chassis, the
// split between the bays, and a lamp and a drive in each one.
//
// It is a set of filled shapes rather than an outline because Fyne recolours
// every fill of an icon to one theme colour (see widgets.Icon): strokes would
// keep their own colour and disappear into a dark background, while the gaps
// between filled shapes survive as detail. The corners are square for the same
// reason - the recolouring round trip drops a rect's rx/ry - and at 20 points
// nobody can tell.
const serverSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
  <rect x="2" y="3" width="20" height="2" fill="#000000"/>
  <rect x="2" y="19" width="20" height="2" fill="#000000"/>
  <rect x="2" y="3" width="2" height="18" fill="#000000"/>
  <rect x="20" y="3" width="2" height="18" fill="#000000"/>
  <rect x="4" y="11" width="16" height="2" fill="#000000"/>
  <circle cx="7" cy="8" r="1.5" fill="#000000"/>
  <circle cx="7" cy="16" r="1.5" fill="#000000"/>
  <rect x="11" y="7.25" width="8" height="1.5" fill="#000000"/>
  <rect x="11" y="15.25" width="8" height="1.5" fill="#000000"/>
</svg>`

// ServerIcon is that glyph, named so the icon cache can tell it from Fyne's
// own resources.
func ServerIcon() fyne.Resource {
	return fyne.NewStaticResource("server-rack.svg", []byte(serverSVG))
}
