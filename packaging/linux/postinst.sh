#!/bin/sh
# Refresh the desktop and icon caches so the launcher and icon show up
# without a new login. Each tool is optional.
# Also puts /usr/bin/axonops-workbench back when it is gone or dangling: the
# Electron package's removal script deletes that link after the new package has
# been unpacked (deb) or configured (rpm), when it is upgraded by this one.
set -e
if [ ! -e /usr/bin/axonops-workbench ]; then
  ln -sf /opt/axonops-workbench/workbench /usr/bin/axonops-workbench
fi
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
