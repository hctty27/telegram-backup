const SECURITY_HEADERS = {
  "x-content-type-options": "nosniff",
  "x-frame-options": "DENY",
  "referrer-policy": "strict-origin-when-cross-origin",
  "permissions-policy": "camera=(), microphone=(), geolocation=()",
};

const CONTENT_SECURITY_POLICY =
  "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

function plainResponse(body, status, method) {
  return new Response(method === "HEAD" ? null : body, {
    status,
    headers: {
      ...SECURITY_HEADERS,
      "content-type": "text/plain; charset=utf-8",
      "cache-control": "no-store",
    },
  });
}

export default {
  async fetch(request, env) {
    const method = request.method.toUpperCase();
    if (method !== "GET" && method !== "HEAD") {
      return plainResponse("Method Not Allowed", 405, method);
    }

    const url = new URL(request.url);
    const assetURL = new URL(url);

    // Resolve the root explicitly because html_handling is set to "none".
    if (url.pathname === "/" || url.pathname === "") {
      assetURL.pathname = "/index.html";
    } else if (url.pathname === "/privacy" || url.pathname === "/privacy/") {
      // Keep the public privacy URL clean while storing a normal HTML file.
      assetURL.pathname = "/privacy.html";
    }

    const assetRequest = new Request(assetURL.toString(), request);
    const assetResponse = await env.ASSETS.fetch(assetRequest);
    if (assetResponse.status === 404) {
      return plainResponse("404 Not Found", 404, method);
    }

    const headers = new Headers(assetResponse.headers);
    for (const [name, value] of Object.entries(SECURITY_HEADERS)) {
      headers.set(name, value);
    }

    const contentType = headers.get("content-type") || "";
    if (contentType.includes("text/html")) {
      headers.set("content-security-policy", CONTENT_SECURITY_POLICY);
      headers.set("cache-control", "public, max-age=300");
    } else if (url.pathname === "/robots.txt") {
      headers.set("cache-control", "public, max-age=3600");
    }

    return new Response(method === "HEAD" ? null : assetResponse.body, {
      status: assetResponse.status,
      statusText: assetResponse.statusText,
      headers,
    });
  },
};
