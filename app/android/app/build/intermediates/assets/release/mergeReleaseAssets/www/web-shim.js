/*
 * CryHub Mobile WebView 壳注入脚本（由 scripts/build-apk.mjs 注入 index.html 头部，先于应用代码执行）。
 * 作用：
 *  1. 拦截 H5 的 Blob / data 链接下载（<a download> 点击），改为经 CryHubAndroid 桥保存到
 *     系统「下载/CryHub」目录（WebView 自身不处理 blob 下载）。
 *  2. window.open 外部链接改走系统浏览器。
 */
(function () {
  var bridge = window.CryHubAndroid;
  if (!bridge) return;

  var blobUrls = new Map();
  var origCreate = URL.createObjectURL;
  if (typeof origCreate === 'function') {
    URL.createObjectURL = function (obj) {
      var url = origCreate.call(URL, obj);
      try {
        if (obj && typeof Blob !== 'undefined' && obj instanceof Blob) {
          blobUrls.set(url, obj);
        }
      } catch (e) {
        /* ignore */
      }
      return url;
    };
  }

  function saveBlob(name, blob) {
    var reader = new FileReader();
    reader.onload = function () {
      try {
        var dataUrl = String(reader.result || '');
        var idx = dataUrl.indexOf(',');
        var b64 = idx >= 0 ? dataUrl.slice(idx + 1) : '';
        bridge.saveBase64File(name || 'download', b64, (blob && blob.type) || '');
      } catch (e) {
        /* ignore */
      }
    };
    reader.onerror = function () {
      /* ignore */
    };
    reader.readAsDataURL(blob);
  }

  function saveDataUrl(name, dataUrl) {
    try {
      var idx = dataUrl.indexOf(',');
      if (idx < 0) return false;
      var meta = dataUrl.slice(0, idx);
      var payload = dataUrl.slice(idx + 1);
      var isBase64 = /;base64/i.test(meta);
      var mime = meta.replace(/^data:/i, '').split(';')[0] || 'application/octet-stream';
      if (!isBase64) {
        var bin = '';
        var decoded = '';
        try {
          decoded = decodeURIComponent(payload);
        } catch (e) {
          decoded = payload;
        }
        for (var i = 0; i < decoded.length; i++) bin += String.fromCharCode(decoded.charCodeAt(i) & 0xff);
        payload = btoa(bin);
      }
      bridge.saveBase64File(name || 'download', payload, mime);
      return true;
    } catch (e) {
      return false;
    }
  }

  var origClick = HTMLAnchorElement.prototype.click;
  HTMLAnchorElement.prototype.click = function () {
    try {
      var hasDownload = this.hasAttribute('download');
      var href = this.href || '';
      if (hasDownload && href.indexOf('blob:') === 0) {
        var blob = blobUrls.get(href);
        if (blob) {
          saveBlob(this.getAttribute('download') || 'download', blob);
          return;
        }
      }
      if (hasDownload && href.indexOf('data:') === 0) {
        if (saveDataUrl(this.getAttribute('download') || 'download', href)) return;
      }
    } catch (e) {
      /* fall through */
    }
    return origClick.apply(this, arguments);
  };

  var origOpen = window.open;
  if (typeof origOpen === 'function') {
    window.open = function (url) {
      var target = String(url || '');
      if (bridge.openExternal && /^https?:\/\//i.test(target)) {
        bridge.openExternal(target);
        return null;
      }
      return origOpen.apply(window, arguments);
    };
  }
})();
