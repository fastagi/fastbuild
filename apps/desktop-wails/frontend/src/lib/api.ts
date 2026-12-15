// The only file that imports generated bindings. Pages call these functions, so
// a changed Go signature surfaces here first.
import * as Secret from '#bindings/github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/secret/handler';
import * as Setting from '#bindings/github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/setting/handler';
import type { Settings } from '#bindings/github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/setting/models';
import * as System from '#bindings/github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/system/handler';

export type { Settings };

export const api = {
  secrets: { list: Secret.List, save: Secret.Save, remove: Secret.Delete },
  settings: { get: Setting.Get, update: Setting.Update },
  system: { info: System.Info },
};
