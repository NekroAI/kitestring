# Finder coordinates are in points. dmgbuild combines the 1x and 2x artwork.
files = [defines['app']]
symlinks = {'Applications': '/Applications'}
icon = defines['assets'] + '/Kite.icns'
background = defines['assets'] + '/install.png'
window_rect = ((180, 150), (660, 414))
icon_locations = {'纸鸢.app': (163, 218), 'Applications': (497, 218)}
icon_size = 108
text_size = 14
show_toolbar = False
show_sidebar = False
show_status_bar = False
show_pathbar = False
default_view = 'icon-view'
format = 'UDZO'
