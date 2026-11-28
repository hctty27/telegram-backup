import {useEffect,useState} from "react"
import {useQuery,useQueryClient} from "@tanstack/react-query"
import {Card} from "@/components/ui/card"
import {apiFetch} from "@/lib/api"

type Row=Record<string,string|number|boolean|null>
type Login={state:string;attempt_id?:string;method?:string;qr?:string;expires?:string;deadline?:string;channel?:string;code_length?:number;can_resend?:boolean;resend_at?:string;error?:string;retry_at?:string}
const loginLabels:Record<string,string>={idle:"未授权",connecting:"正在连接",waiting:"等待扫码",code:"等待验证码",password:"等待二次验证",checking:"正在验证",cancelling:"正在取消",cancelled:"已取消",expired:"已超时",authorized:"已授权",failed:"授权失败"}
const loginErrors:Record<string,string>={invalid_code:"验证码错误，请重新输入。",invalid_password:"二次验证密码错误，请重试。",invalid_phone:"手机号无效，请检查国际区号。",phone_banned:"Telegram 拒绝此手机号登录。",code_expired:"验证码已失效，请重新发起登录。",rate_limited:"Telegram 限制登录频率，请在限制结束后重试。",unsupported_channel:"Telegram 要求当前未支持的验证方式，请改用扫码授权。",resend_unavailable:"Telegram 没有可用的重发渠道，请改用扫码或稍后重试。",signup_required:"该号码尚未注册 Telegram，请先在官方客户端注册。",restart_required:"Telegram 要求重新发起授权。",identity_changed:"该账号记录已绑定其他 Telegram 用户，请新建账号记录。",attempts_exhausted:"尝试次数过多，请重新发起授权。",timeout:"授权超时，请重新发起。",login_failed:"授权失败，请检查连接、API 凭据或改用另一种登录方式。"}
const channelLabels:Record<string,string>={app:"请查看已登录 Telegram 客户端内的官方登录通知。",sms:"请查看手机短信。",call:"请接听 Telegram 的验证码语音电话。",missed_call:"请输入 Telegram 来电号码末尾指定长度的数字。"}
const activeLogin=(state?:string)=>["connecting","waiting","code","password","checking","cancelling"].includes(state||"")
const control="form-control min-w-0 max-w-full rounded-lg border border-border bg-background px-3 py-2 text-base md:text-sm"
const button="min-h-11 max-w-full rounded-lg border border-border bg-card px-3 py-2 text-sm font-medium hover:bg-background"
const primary="min-h-11 max-w-full rounded-lg bg-blue-600 px-3 py-2 text-sm font-medium text-white hover:bg-blue-700"

async function request<T>(path:string,method="GET",body?:unknown):Promise<T>{
 const r=await apiFetch(path,{method,headers:body===undefined?{}:{"Content-Type":"application/json"},body:body===undefined?undefined:JSON.stringify(body)})
 if(!r.ok)throw new Error(r.status===401?"管理令牌无效":r.status===409?"当前状态不允许此操作":r.status===404?"工作引擎未启用":"操作失败，请检查连接与配置（"+r.status+"）")
 return r.json()
}
export function useCapabilities(){
 return useQuery({queryKey:["capabilities"],queryFn:()=>request<{workers_enabled:boolean;google_oauth?:boolean}>("capabilities"),retry:false})
}

export function AdminControls({page,rows}:{page:string;rows:Row[]}){
 const caps=useCapabilities()
 if(!caps.data?.workers_enabled)return null
 if(page==="accounts")return <Accounts rows={rows}/>
 if(page==="storage")return <Storage rows={rows}/>
 if(page==="chats")return <Chats rows={rows}/>
 if(page==="tasks")return <Tasks rows={rows}/>
 return null
}
function useAction(){
 const qc=useQueryClient()
 const [busy,setBusy]=useState(false),[notice,setNotice]=useState(""),[error,setError]=useState(false)
 async function run(fn:()=>Promise<string>){
  if(busy)return
  setBusy(true);setNotice("");setError(false)
  try{setNotice(await fn());await qc.invalidateQueries()}catch(e){setError(true);setNotice(e instanceof Error?e.message:"操作失败")}finally{setBusy(false)}
 }
 return {busy,run,message:notice&&<p role="status" className={error?"text-sm text-red-500":"text-sm text-muted-foreground"}>{notice}</p>}
}
function Accounts({rows}:{rows:Row[]}){
 const [apiID,setAPIID]=useState(""),[hash,setHash]=useState(""),[name,setName]=useState(""),[account,setAccount]=useState(""),[method,setMethod]=useState<"qr"|"phone">("qr"),[phone,setPhone]=useState(""),[code,setCode]=useState(""),[password,setPassword]=useState(""),[now,setNow]=useState(Date.now)
 const a=useAction(),qc=useQueryClient()
 const key=["login",account]
 const login=useQuery({queryKey:key,queryFn:()=>request<Login>("accounts/"+account+"/login"),enabled:!!account,refetchInterval:q=>activeLogin(q.state.data?.state)?1500:false})
 const status=login.data,active=activeLogin(status?.state),retry=Math.max(0,Math.ceil((Date.parse(status?.retry_at||"")-now)/1000)||0),resend=Math.max(0,Math.ceil((Date.parse(status?.resend_at||"")-now)/1000)||0)
 useEffect(()=>{const timer=window.setInterval(()=>setNow(Date.now()),1000);return ()=>window.clearInterval(timer)},[])
 useEffect(()=>{if(status?.state==="authorized")void qc.invalidateQueries({queryKey:["accounts"]})},[status?.state,qc])
 const clearSecrets=()=>{setPhone("");setCode("");setPassword("")}
 async function perform(action:string,body?:unknown){
  const result=await request<Login>("accounts/"+account+"/"+action,"POST",body)
  qc.setQueryData(key,result)
 }
 function submit(action:string,body:Record<string,string>,message:string){
  if(!status?.attempt_id)return
  const attempt_id=status.attempt_id
  void a.run(async()=>{await perform(action,{attempt_id,...body});return message})
 }
 return <Card className="admin-card min-w-0 space-y-4 p-4 sm:p-5"><h2 className="font-medium">添加与授权 Telegram 账号</h2><form className="grid gap-3 sm:grid-cols-2" onSubmit={e=>{e.preventDefault();void a.run(async()=>{
  const result=await request<{id:string}>("accounts","POST",{api_id:Number(apiID),api_hash:hash,name})
  setHash("");setAPIID("");setName("");setAccount(result.id);clearSecrets();return "账号已创建，请选择授权方式。"
 })}}>
 <label className="grid min-w-0 gap-1 text-sm">账号备注<input className={control} value={name} onChange={e=>setName(e.target.value)} required maxLength={200}/></label>
 <label className="grid min-w-0 gap-1 text-sm">API ID<input className={control} type="number" min={1} value={apiID} onChange={e=>setAPIID(e.target.value)} required/></label>
 <label className="grid min-w-0 gap-1 text-sm sm:col-span-2">API Hash<input className={control} type="password" autoComplete="off" value={hash} onChange={e=>setHash(e.target.value)} required minLength={32} maxLength={32}/></label>
 <button disabled={a.busy||active} className={primary}>创建账号</button></form>
 <div className="space-y-3 border-t border-border pt-4"><select aria-label="选择 Telegram 账号" className={control+" w-full"} value={account} disabled={a.busy||active} onChange={e=>{setAccount(e.target.value);clearSecrets()}}><option value="">选择账号</option>{rows.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.display_name||r.id)}</option>)}</select>
 {account&&<div className="grid grid-cols-2 gap-2" role="group" aria-label="授权方式"><button className={method==="qr"?primary:button} aria-pressed={method==="qr"} disabled={active||a.busy} onClick={()=>{setMethod("qr");clearSecrets()}}>二维码登录</button><button className={method==="phone"?primary:button} aria-pressed={method==="phone"} disabled={active||a.busy} onClick={()=>{setMethod("phone");clearSecrets()}}>手机号登录</button></div>}
 {!active&&account&&method==="qr"&&<button className={button} disabled={a.busy||login.isPending||retry>0} onClick={()=>void a.run(async()=>{await perform("qr");return "扫码授权已启动"})}>扫码授权</button>}
 {!active&&account&&method==="phone"&&<form className="grid gap-2 sm:flex" onSubmit={e=>{e.preventDefault();const value=phone.trim();setPhone("");void a.run(async()=>{await perform("phone",{phone:value});return "已请求 Telegram 发送验证码"})}}><label className="grid min-w-0 flex-1 gap-1 text-sm">手机号（含国际区号）<input className={control} type="tel" autoComplete="tel" value={phone} onChange={e=>setPhone(e.target.value)} required pattern="[+][1-9][0-9]{6,14}" placeholder="+8613800000000"/></label><button className={primary+" self-end"} disabled={a.busy||login.isPending||retry>0}>发送验证码</button></form>}
 <button className={button} disabled={!account||a.busy||active} onClick={()=>void a.run(async()=>{const d=await request<{imported:number}>("accounts/"+account+"/chats","POST");return "已刷新 "+d.imported+" 个会话"})}>刷新群组</button>
 </div>
 {account&&login.isError&&<p className="text-sm text-red-500">授权状态查询失败，请刷新重试。</p>}
 {account&&status&&status.state!=="idle"&&<div className="space-y-3 rounded-lg border border-border p-4"><p className="text-sm">授权状态：{loginLabels[status.state]||"未知状态"}</p>
 {status.error&&<p role="alert" className="text-sm text-red-500">{loginErrors[status.error]||"授权失败，请重试。"}</p>}
 {retry>0&&<p className="text-sm text-muted-foreground">请在 {retry} 秒后重试。</p>}
 {status.state==="waiting"&&status.qr&&<><img className="login-qr" src={status.qr} alt="Telegram 登录二维码" width={256} height={256}/><p className="text-sm text-muted-foreground">Telegram → 设置 → 设备 → 连接桌面设备；二维码自动刷新。</p></>}
 {status.state==="code"&&<><p className="text-sm text-muted-foreground">{channelLabels[status.channel||""]||"请输入 Telegram 提供的验证码。"}</p><form className="grid gap-2 sm:flex" onSubmit={e=>{e.preventDefault();const value=code;setCode("");submit("code",{code:value},"已提交验证码")}}><input aria-label="Telegram 验证码" className={control+" flex-1"} inputMode="numeric" autoComplete="one-time-code" type="text" pattern="[0-9]+" minLength={status.code_length||1} maxLength={status.code_length||20} value={code} onChange={e=>setCode(e.target.value.replace(/[^0-9]/g,""))} required/><button className={primary} disabled={a.busy}>验证验证码</button></form>{status.can_resend?<button className={button} disabled={a.busy||resend>0} onClick={()=>{setCode("");submit("resend",{},"已请求重发验证码")}}>{resend>0?"重新发送（"+resend+"秒）":"重新发送验证码"}</button>:<p className="text-xs text-muted-foreground">Telegram 未提供可用的重发渠道。</p>}</>}
 {status.state==="password"&&<form className="grid gap-2 sm:flex" onSubmit={e=>{e.preventDefault();const value=password;setPassword("");submit("password",{password:value},"已提交二次验证")}}><input aria-label="二次验证密码" className={control+" flex-1"} type="password" value={password} autoComplete="off" onChange={e=>setPassword(e.target.value)} required maxLength={1024}/><button className={primary} disabled={a.busy}>验证</button></form>}
 {active&&<button className={button} disabled={a.busy||status.state==="cancelling"} onClick={()=>{clearSecrets();submit("cancel",{},"已请求取消授权")}}>取消授权</button>}
 {status.state==="authorized"&&<p className="text-sm text-emerald-600">已授权，可刷新群组。</p>}
 </div>}{a.message}</Card>
}
function Storage({rows}:{rows:Row[]}){
 const caps=useCapabilities()
 const [authorizeURL,setAuthorizeURL]=useState(""),[name,setName]=useState(""),[clientID,setClientID]=useState(""),[secret,setSecret]=useState(""),[oauth,setOAuth]=useState(""),[folder,setFolder]=useState(""),[selected,setSelected]=useState(""),a=useAction()
 return <Card className="admin-card min-w-0 space-y-4 p-4 sm:p-5">
 <h2 className="font-medium">添加 Google Drive</h2>
 <p className="text-sm text-muted-foreground">支持 Web OAuth 客户端授权，也可导入桌面 rclone 授权 Token。凭据在数据库内加密保存。</p>
 <a href="https://rclone.org/drive/#making-your-own-client-id" target="_blank" rel="noreferrer" className="text-sm text-primary">查看官方 OAuth 配置指南</a>
 <form className="grid gap-3 sm:grid-cols-2" onSubmit={e=>{e.preventDefault();void a.run(async()=>{
  await request("storage","POST",{name,client_id:clientID,client_secret:secret,token:oauth,root_folder_id:folder});setSecret("");setOAuth("");setName("");setClientID("");setFolder("");return "连接测试通过，Google Drive 已加密保存"
 })}}>
 <label className="grid min-w-0 gap-1 text-sm">远端名称<input className={control} value={name} onChange={e=>setName(e.target.value)} required pattern="[A-Za-z0-9][A-Za-z0-9_.-]{0,63}" placeholder="drive"/></label>
 <label className="grid min-w-0 gap-1 text-sm">根文件夹 ID（可选）<input className={control} value={folder} onChange={e=>setFolder(e.target.value)} maxLength={256}/></label>
 <label className="grid min-w-0 gap-1 text-sm sm:col-span-2">OAuth Client ID<input className={control} value={clientID} onChange={e=>setClientID(e.target.value)} required maxLength={256}/></label>
 <label className="grid min-w-0 gap-1 text-sm sm:col-span-2">OAuth Client Secret<input className={control} type="password" autoComplete="off" value={secret} onChange={e=>setSecret(e.target.value)} required maxLength={256}/></label>
 <label className="grid min-w-0 gap-1 text-sm sm:col-span-2">rclone OAuth Token JSON<textarea className={control+" min-h-28 font-mono"} autoComplete="off" spellCheck={false} value={oauth} onChange={e=>setOAuth(e.target.value)} maxLength={32768}/></label>
 <div className="flex flex-wrap gap-2 sm:col-span-2"><button className={primary} disabled={a.busy||!oauth}>导入 Token 并保存</button>{caps.data?.google_oauth&&<button type="button" className={button} disabled={a.busy||!name||!clientID||!secret} onClick={()=>void a.run(async()=>{setAuthorizeURL("");const d=await request<{url:string}>("storage/oauth/start","POST",{name,client_id:clientID,client_secret:secret,token:"",root_folder_id:folder});setAuthorizeURL(d.url);setSecret("");return "授权链接已生成，请打开链接完成 Google 授权"})}>生成 Google 授权链接</button>}</div>
 </form>{authorizeURL&&<div className="space-y-2 text-sm"><a href={authorizeURL} target="_blank" rel="noreferrer" className="text-primary underline">前往 Google 官方授权页面</a><p className="text-muted-foreground">完成授权后返回此页面，点击顶部刷新按钮查看已添加的远端。授权链接十分钟内有效。</p></div>}
 <div className="flex flex-wrap gap-2 border-t border-border pt-4"><select className={control} value={selected} onChange={e=>setSelected(e.target.value)} aria-label="选择云存储"><option value="">选择已配置的远端</option>{rows.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.name)}</option>)}</select><button className={button} disabled={!selected||a.busy} onClick={()=>void a.run(async()=>{await request("storage/"+selected+"/test","POST");return "连接测试通过"})}>测试连接</button></div>{a.message}</Card>
}
function Chats({rows}:{rows:Row[]}){
 const [chat,setChat]=useState(""),[remote,setRemote]=useState(""),[interval,setInterval]=useState(300),[enabled,setEnabled]=useState(true),[download,setDownload]=useState(true),[upload,setUpload]=useState(true),a=useAction()
 const remotes=useQuery({queryKey:["storage"],queryFn:()=>request<Row[]>("storage")})
 function selectChat(id:string){setChat(id);const row=rows.find(r=>String(r.id)===id);setRemote(String(row?.remote_id||""));setInterval(Number(row?.scan_interval_seconds||300));setEnabled(row?.remote_id?Boolean(row.enabled):true);setDownload(row?.download_enabled!==false);setUpload(row?.upload_enabled!==false)}
 const current=rows.find(r=>String(r.id)===chat)
 const stats=useQuery({queryKey:["chat-queue",chat],queryFn:()=>request<Row>("chats/"+chat+"/queue"),enabled:!!chat,refetchInterval:3000,retry:false})
 async function save(scan:boolean,down:boolean,up:boolean){await request("chats/"+chat+"/policy","PUT",{remote_id:remote,enabled:scan,download_enabled:down,upload_enabled:up,scan_interval_seconds:interval});setEnabled(scan);setDownload(down);setUpload(up);return !scan&&!down&&!up?"已暂停全部新工作；正在传输的文件允许完成":"策略已保存"}
 return <Card className="admin-card min-w-0 space-y-3 p-4 sm:p-5"><h2 className="font-medium">备份策略</h2><p className="text-xs text-muted-foreground">选择群组查看或修改策略，未保存的修改不会自动应用。</p><div className="grid max-h-60 gap-2 overflow-y-auto sm:grid-cols-2 xl:grid-cols-3">{rows.map(r=><button type="button" key={String(r.id)} aria-pressed={chat===String(r.id)} disabled={a.busy} className={"min-w-0 rounded-lg border p-3 text-left "+(chat===String(r.id)?"border-primary bg-blue-500/10":"border-border hover:bg-background")} onClick={()=>selectChat(String(r.id))}><span className="block break-all text-sm font-medium">{String(r.title||r.id)}</span><span className="mt-1 block text-xs text-muted-foreground">{r.remote_id?(r.enabled?"扫描已开启":"扫描已关闭")+" · "+(r.download_enabled===false?"下载关闭":"下载开启")+" · "+(r.upload_enabled===false?"上传关闭":"上传开启"):"未配置备份策略"}</span></button>)}</div><form className="policy-form grid min-w-0 gap-3 sm:grid-cols-2 lg:flex lg:flex-wrap lg:items-end" onSubmit={e=>{e.preventDefault();void a.run(async()=>{return save(enabled,download,upload)})}}>
 <label className="grid min-w-0 gap-1 text-sm">群组<select className={control} value={chat} onChange={e=>selectChat(e.target.value)} required><option value="">选择群组</option>{rows.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.title||r.id)}</option>)}</select></label>
 <label className="grid min-w-0 gap-1 text-sm">云存储<select className={control} value={remote} onChange={e=>setRemote(e.target.value)} required disabled={!!current?.remote_id}><option value="">选择远端</option>{(remotes.data||[]).filter(r=>r.enabled).map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.name)}</option>)}</select></label>
 <label className="grid min-w-0 gap-1 text-sm">扫描间隔（秒）<input className={control+" w-full lg:w-32"} type="number" min={60} max={86400} value={interval} onChange={e=>setInterval(Number(e.target.value))} required/></label>
 <label className="flex items-center gap-2 py-2 text-sm"><input type="checkbox" checked={enabled} onChange={e=>setEnabled(e.target.checked)}/>自动扫描</label><label className="flex items-center gap-2 py-2 text-sm"><input type="checkbox" checked={download} onChange={e=>setDownload(e.target.checked)}/>自动下载</label><label className="flex items-center gap-2 py-2 text-sm"><input type="checkbox" checked={upload} onChange={e=>setUpload(e.target.checked)}/>自动上传</label><button className={primary} disabled={!chat||!remote||a.busy}>保存策略</button><button type="button" className={button} disabled={!current?.enabled||a.busy} onClick={()=>void a.run(async()=>{await request("chats/"+chat+"/sync","POST");return "已请求立即扫描"})}>立即同步</button></form>
 <div className="flex flex-wrap gap-2"><button type="button" className={button} disabled={!current?.remote_id||a.busy} onClick={()=>void a.run(()=>save(false,false,false))}>暂停全部</button><button type="button" className={button} disabled={!current?.remote_id||a.busy} onClick={()=>void a.run(()=>save(true,true,true))}>恢复全部</button></div>
 <p className="text-xs text-muted-foreground">暂停仅阻止新任务开始，已领取的文件允许完成；已验证文件仍会安全清理。每群组历史积压达到 500 时等待，降至 200 后恢复；实时发现先持久化，再按容量入队。现有策略的远端不可直接更换。</p>
 {chat&&stats.isError&&<p className="text-sm text-muted-foreground">暂时无法读取队列统计</p>}
 {stats.data&&<div className="space-y-2"><h3 className="text-sm font-medium">当前群组任务统计</h3>{stats.data.backpressured&&<p className="text-sm text-muted-foreground">历史扫描等待队列容量</p>}<div className="grid grid-cols-2 gap-2 sm:grid-cols-4">{[["等待下载","waiting_download"],["正在下载","downloading"],["等待上传","waiting_upload"],["正在上传","uploading"],["等待清理","cleanup"],["已完成","completed"],["失败或受限","failed"]].map(([label,key])=><div key={key} className="min-w-0 rounded-lg border border-border p-3"><div className="text-xs text-muted-foreground">{label}</div><div className="text-lg font-medium tabular-nums">{Number(stats.data?.[key]||0).toLocaleString()}</div></div>)}</div><p className="text-sm text-muted-foreground">待处理媒体源大小：{(Number(stats.data.pending_bytes||0)/1024**3).toFixed(2)} GiB</p></div>}{a.message}</Card>
}

function Tasks({rows}:{rows:Row[]}){
 const [id,setID]=useState(""),[selected,setSelected]=useState<string[]>([]),a=useAction()
 const failed=rows.filter(r=>r.queue_state==="discarded"||r.queue_state==="cancelled")
 const ids=failed.map(r=>String(r.id)),chosen=selected.filter(i=>ids.includes(i)),limit=50
 if(failed.length===0&&!a.message)return null
 return <Card className="admin-card min-w-0 space-y-3 p-4 sm:p-5"><h2 className="font-medium">失败任务恢复</h2><div className="flex flex-wrap gap-2"><select className={control} aria-label="选择失败任务" value={id} onChange={e=>setID(e.target.value)}><option value="">选择任务</option>{failed.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.filename)}</option>)}</select><button className={primary} disabled={!id||a.busy} onClick={()=>void a.run(async()=>{await request("tasks/"+id+"/retry","POST");setID("");return "已重新入队"})}>重试</button></div><div className="space-y-3 border-t border-border pt-3"><div className="flex flex-wrap items-center justify-between gap-2"><p className="text-sm font-medium">批量重试（当前返回记录）</p><button type="button" className={button} disabled={a.busy||!ids.length} onClick={()=>setSelected(chosen.length?[]:ids.slice(0,limit))}>{chosen.length?"清除选择":"选择前 "+Math.min(limit,ids.length)+" 项"}</button></div><div className="max-h-52 space-y-1 overflow-y-auto">{failed.map(r=><label key={String(r.id)} className="flex min-h-11 min-w-0 items-center gap-2 rounded-md px-2 text-sm hover:bg-background"><input type="checkbox" checked={chosen.includes(String(r.id))} disabled={a.busy||(!chosen.includes(String(r.id))&&chosen.length>=limit)} onChange={e=>setSelected(old=>e.target.checked?[...old.filter(i=>ids.includes(i)),String(r.id)]:old.filter(i=>i!==String(r.id)))}/><span className="min-w-0 break-all">{String(r.filename)}</span></label>)}</div><button type="button" className={primary} disabled={a.busy||!chosen.length} onClick={()=>void a.run(async()=>{let ok=0;const rejected:string[]=[];for(const task of chosen){try{await request("tasks/"+task+"/retry","POST");ok++}catch{rejected.push(task)}}setSelected(rejected);return "重新入队 "+ok+" 项，未成功 "+rejected.length+" 项"})}>重试选中项（{chosen.length}）</button><p className="text-xs text-muted-foreground">每次最多 50 项，逐个提交重试请求；不删除本地或云端文件。</p></div>{a.message}</Card>
}
