// SPDX-License-Identifier: GPL-3.0-or-later
// The only bridge between the page and the desktop shell. The page never sends
// file paths: it can only act on a file the person just saved, by its id.
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('proxyPressDesktop', {
  connect(handlers) {
    ipcRenderer.on('desktop:command', (_event, name) => handlers.command(name));
    ipcRenderer.on('desktop:open-files', (_event, files) => handlers.openFiles(files));
    ipcRenderer.on('desktop:notice', (_event, message) => handlers.notice(message));
    ipcRenderer.on('desktop:saved', (_event, file) => handlers.saved(file));
    ipcRenderer.on('desktop:saving', (_event, id) => handlers.saving(id));
    ipcRenderer.on('desktop:not-saved', (_event, id) => handlers.notSaved(id));
    ipcRenderer.on('desktop:flush', async (_event, id) => {
      let ok = false;
      try { ok = await handlers.flush(); } catch {}
      ipcRenderer.send('desktop:flushed', id, ok === true);
    });
    ipcRenderer.send('desktop:ready');
  },
  showSaved: id => ipcRenderer.send('desktop:show-saved', id)
});
