(function (global) {
    'use strict';

    const API_ORIGIN = global.location.origin;
    const BASE_URL = new URL(API_ORIGIN);

    function apiUrl(path) {
        const url = new URL(String(path), BASE_URL);
        if (url.origin !== BASE_URL.origin || !url.pathname.startsWith('/api/')) {
            throw new TypeError('Only TX71 API endpoints are allowed.');
        }
        return url.href;
    }

    function pageUrl(path) {
        const url = new URL(String(path), BASE_URL);
        if (url.origin !== BASE_URL.origin || !['/admin', '/adminx', '/adminx.html'].includes(url.pathname)) {
            throw new TypeError('Only TX71 admin routes are allowed.');
        }
        return url.href;
    }

    Object.defineProperty(global, 'TX71Api', {
        value: Object.freeze({ origin: BASE_URL.origin, url: apiUrl, pageUrl }),
        configurable: false,
        writable: false
    });
})(window);
