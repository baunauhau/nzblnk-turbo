# dmgbuild settings: the app beside a link to Applications, a background with an arrow
# between them. Called by build-app.sh with -D app=... -D background=... -D icon=...
import os.path

app = defines["app"]  # noqa: F821 (given by dmgbuild)
files = [app]
symlinks = {"Applications": "/Applications"}
icon = defines["icon"]  # noqa: F821
background = defines["background"]  # noqa: F821
format = "UDZO"
default_view = "icon-view"
show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
window_rect = ((200, 160), (600, 400))
icon_size = 128
text_size = 13
icon_locations = {os.path.basename(app): (150, 186), "Applications": (450, 186)}
