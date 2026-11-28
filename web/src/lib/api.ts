// Only login sends the original admin token; all other browser requests use
// the HttpOnly cookie. A 401 from an authenticated request invalidates UI state.
export async function apiFetch(path:string,init:RequestInit={}):Promise<Response>{
 const headers=new Headers(init.headers)
 headers.set("X-TGB-Request","1")
 const res=await fetch("/api/"+path,{...init,headers,credentials:"same-origin",cache:"no-store"})
 if(res.status===401&&!path.startsWith("auth/"))window.dispatchEvent(new Event("tgb-session-expired"))
 return res
}
