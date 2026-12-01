import {useEffect,useState} from "react"
import {useQuery,useQueryClient} from "@tanstack/react-query"
import {Card} from "@/components/ui/card"
import {apiFetch} from "@/lib/api"

type Row=Record<string,string|number|boolean|null>
type Login={state:string;attempt_id?:string;method?:string;qr?:string;expires?:string;deadline?:string;channel?:string;code_length?:number;can_resend?:boolean;resend_at?:string;error?:string;retry_at?:string}
const loginLabels:Record<string,string>={idle:"未授权",connecting:"正在连接",waiting:"等待扫码",code:"等待验证码",password:"等待二次验证",checking:"正在验证",cancelling:"正在取消",cancelled:"已取消",expired:"已超时",authorized:"已授权",failed:"授权失败"}
const loginErrors:Record<string,string>={invalid_code:"验证码错误，请重新输入。",invalid_password:"二次验证密码错误，请重试。",invalid_phone:"手机号无效，请检查国际区号。",phone_banned:"Telegram 拒绝此手机号登录。",code_expired:"验证码已失效，请重新发起登录。",rate_limited:"Telegram 限制登录频率，请在限制结束后重试。",unsupported_channel:"Telegram 要求当前未支持的验证方式，请改用扫码授权。",resend_unavailable:"Telegram 没有可用的重发渠道，请改用扫码或稍后重试。",signup_required:"该号码尚未注册 Telegram，请先在官方客户端注册。",restart_required:"Telegram 要求重新发起授权。",identity_changed:"该账号记录已绑定其他 Telegram 用户，请新建账号记录。",attempts_exhausted:"尝试次数过多，请重新发起授权。",timeout:"授权超时，请重新发起。",reauthorization_required:"需要重新授权，请重新发起登录。",login_failed:"授权失败，请检查连接、API 凭据或改用另一种登录方式。"}
const channelLabels:Record<string,string>={app:"请查看已登录 Telegram 客户端内的官方登录通知。",sms:"请查看手机短信。",call:"请接听 Telegram 的验证码语音电话。",missed_call:"请输入 Telegram 来电号码末尾指定长度的数字。"}
const activeLogin=(state?:string)=>["connecting","waiting","code","password","checking","cancelling"].includes(state||"")
const control="form-control min-w-0 max-w-full rounded-lg border border-border bg-background px-3 py-2 text-base md:text-sm"
const button="min-h-11 max-w-full rounded-lg border border-border bg-card px-3 py-2 text-sm font-medium hover:bg-background"
const primary="min-h-11 max-w-full rounded-lg bg-blue-600 px-3 py-2 text-sm font-medium text-white hover:bg-blue-700"

// Only translate application-owned, allowlisted codes. Never display arbitrary
// proxy/server response text, which may contain confidential diagnostics.
const retryRejection:Record<string,string>={
 retry_group_paused:"群组已暂停或该传输阶段未启用，请先恢复备份。",
 retry_group_stopped:"群组已停止，请先重新启动备份。",
 retry_account_disabled:"Telegram 账号已禁用。",
 retry_telegram_auth:"Telegram 授权已失效，请重新登录。",
 retry_telegram_rate_limit:"Telegram 限流冷却中，请等待自动恢复。",
 retry_telegram_network:"Telegram 网络冷却中，请等待自动恢复。",
 retry_storage_disabled:"目标云存储未启用。",
 retry_storage_cooldown:"目标云存储冷却中，请等待恢复。",
 retry_window_full:"下载分派窗口已满（全局、单群组或账号恢复期限制），请稍后重试。",
 retry_task_active:"任务已进入执行队列或仍在执行，不能重复重试。",
 retry_multiple_active:"任务存在多个活跃阶段，请等待自动重试。",
 retry_stage_invalid:"当前任务阶段不支持重试。",
 retry_queue_rejected:"队列未接受重试请求，请刷新后重试。",
 retry_no_terminal_job:"没有可恢复的失败任务，请刷新列表。",
}
async function request<T>(path:string,method="GET",body?:unknown):Promise<T>{
 const r=await apiFetch(path,{method,headers:body===undefined?{}:{"Content-Type":"application/json"},body:body===undefined?undefined:JSON.stringify(body)})
 if(r.status===409&&method==="POST"&&/^tasks\/\d+\/retry$/.test(path)){
  const code=(await r.text()).trim()
  if(Object.prototype.hasOwnProperty.call(retryRejection,code))throw new Error(retryRejection[code])
 }
 if(r.status===409&&method==="POST"&&(path==="tasks/ignore"||/^tasks\/\d+\/unignore$/.test(path))){
  const code=(await r.text()).trim()
  const messages:Record<string,string>={
   ignore_task_not_found:"部分任务已不存在，请刷新任务列表后重试。",
   task_already_excluded:"部分任务已经永久忽略，请刷新任务列表。",
   ignore_task_not_eligible:"只能忽略尚未成功下载、尚未上传云端的任务。",
   task_excluded:"该任务已永久忽略；如需恢复，请先取消忽略。",
   ignore_cleanup_pending:"本地清理尚未完成，请稍后再取消忽略。"
  }
  if(messages[code])throw new Error(messages[code])
 }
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
export function backupState(row?:Row){if(!row?.remote_id)return "未配置";if(row.desired_state==="stopped"||row.stopped_at)return row.cancellation_pending?"停止中":"已停止";if(row.desired_state==="running")return row.history_backup_complete?"已完成":"已启用";if(row.desired_state==="paused")return row.pause_pending?"暂停中":"已暂停";if(row.desired_state==="legacy_partial")return "旧策略部分启用";const flags=[Boolean(row.enabled),row.download_enabled!==false,row.upload_enabled!==false];return flags.every(Boolean)?(row.history_backup_complete?"已完成":"已启用"):flags.every(v=>!v)?"已暂停":"旧策略部分启用"}
function Chats({rows}:{rows:Row[]}){
 const [chat,setChat]=useState(""),[remote,setRemote]=useState(""),[interval,setInterval]=useState(300),[mode,setMode]=useState("all"),[mask,setMask]=useState(31),a=useAction()
 const [remoteSearch,setRemoteSearch]=useState(""),[remotePage,setRemotePage]=useState(0),[pickedRemote,setPickedRemote]=useState<Row|undefined>()
 const remotes=useQuery({queryKey:["storage","picker",remoteSearch,remotePage],queryFn:()=>request<{rows:Row[];total:number}>("storage?"+new URLSearchParams({limit:"25",offset:String(remotePage*25),search:remoteSearch.trim(),state:"true"})),enabled:!!chat})
 const remoteRows=remotes.data?.rows||[]
 const remoteTotal=remotes.data?.total||0
 useEffect(()=>{if(remotes.data&&remotePage>Math.max(0,Math.ceil(remoteTotal/25)-1))setRemotePage(Math.max(0,Math.ceil(remoteTotal/25)-1))},[remotePage,remoteTotal,remotes.data])
 function selectChat(id:string){setChat(id);setPickedRemote(undefined);setRemoteSearch("");setRemotePage(0);const row=rows.find(r=>String(r.id)===id);setRemote(String(row?.remote_id||""));setInterval(Number(row?.scan_interval_seconds||300));setMode(String(row?.backup_mode||"all"));setMask(Number(row?.media_mask||31));}
 const current=rows.find(r=>String(r.id)===chat)
 const scanLabels:Record<string,string>={unconfigured:"未配置",new_only:"仅新消息",complete:"历史扫描完成",paused:"已暂停",auth_required:"等待 Telegram 重新授权",cooldown:"Telegram 冷却",backpressure:"队列背压",scanning:"扫描中",retry_wait:"等待重试",scan_error:"扫描异常",waiting:"等待扫描"}
 const dateText=(v:Row[string]|undefined)=>v?new Date(String(v)).toLocaleString():"—"
 const stats=useQuery({queryKey:["chat-queue",chat],queryFn:()=>request<Row>("chats/"+chat+"/queue"),enabled:!!chat,refetchInterval:3000,retry:false})
 async function save(){if(current?.remote_id){await request("chats/"+chat+"/policy","PATCH",{scan_interval_seconds:interval,...(mask!==Number(current.media_mask||31)?{media_mask:mask}:{})});return "设置已保存，备份状态不变"}await request("chats/"+chat+"/policy","PUT",{remote_id:remote,enabled:true,download_enabled:true,upload_enabled:true,scan_interval_seconds:interval,backup_mode:mode,media_mask:mask});return "已启用自动备份"}
 async function changeState(running:boolean){await request("chats/"+chat+"/backup-state","POST",{running});return running?"已恢复自动备份":"已请求暂停；已开始的传输允许完成"}
 return <Card className="admin-card min-w-0 space-y-3 p-4 sm:p-5"><h2 className="font-medium">备份策略</h2><p className="text-xs text-muted-foreground">可先在下方列表搜索或翻页，再选择当前页群组进行配置。启用备份后，自动扫描、下载、上传和校验清理由系统统一执行。</p><form className="policy-form grid min-w-0 gap-3 sm:grid-cols-2 lg:flex lg:flex-wrap lg:items-end" onSubmit={e=>{e.preventDefault();void a.run(async()=>{return save()})}}>
 <label className="grid min-w-0 gap-1 text-sm">群组<select aria-label="群组" className={control} value={chat} onChange={e=>selectChat(e.target.value)} required disabled={a.busy}><option value="">选择群组</option>{rows.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.title||r.id)}</option>)}</select></label>
 <div className="grid min-w-0 gap-2"><label className="grid min-w-0 gap-1 text-sm">云存储<select aria-label="云存储" className={control} value={remote} onChange={e=>{const id=e.target.value;setRemote(id);setPickedRemote(remoteRows.find(r=>String(r.id)===id))}} required disabled={!chat||!!current?.remote_id||a.busy||remotes.isPending}><option value="">选择远端</option>{remote&&!remoteRows.some(r=>String(r.id)===remote)&&<option value={remote}>{pickedRemote&&String(pickedRemote.id)===remote?String(pickedRemote.name):"已绑定云存储 #"+remote}</option>}{remoteRows.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.name)}</option>)}</select></label>
 {chat&&!current?.remote_id&&<><input aria-label="搜索云存储" className={control+" w-full"} type="search" placeholder="搜索已启用云存储" value={remoteSearch} maxLength={128} disabled={a.busy} onChange={e=>{setRemoteSearch(e.target.value);setRemotePage(0)}}/><div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground"><button type="button" className={button} disabled={a.busy||remotePage===0||remotes.isFetching} onClick={()=>setRemotePage(p=>p-1)}>上一页云存储</button><span>{remotePage+1}/{Math.max(1,Math.ceil(remoteTotal/25))} · {remoteTotal} 个</span><button type="button" className={button} disabled={a.busy||(remotePage+1)*25>=remoteTotal||remotes.isFetching} onClick={()=>setRemotePage(p=>p+1)}>下一页云存储</button></div>{remotes.isError&&<p role="alert" className="text-sm text-muted-foreground">云存储读取失败 <button type="button" onClick={()=>void remotes.refetch()}>重试</button></p>}</>}</div>
 <label className="grid min-w-0 gap-1 text-sm">补偿扫描间隔（秒）<input aria-label="补偿扫描间隔（秒）" className={control+" w-full lg:w-32"} type="number" min={60} max={86400} value={interval} onChange={e=>setInterval(Number(e.target.value))} required/></label>
 <label className="grid min-w-0 gap-1 text-sm">备份范围<select aria-label="备份范围" className={control} value={mode} onChange={e=>setMode(e.target.value)} disabled={!!current?.remote_id||a.busy}><option value="all">历史消息 + 新消息</option><option value="new">仅新消息</option><option value="history">仅历史消息</option></select><span className="text-xs text-muted-foreground">首次启动确定消息边界，已有策略不直接更改范围。</span></label>
 <fieldset className="min-w-0 space-y-2" disabled={a.busy}><legend className="text-sm">媒体类型</legend><div className="flex flex-wrap gap-3">{[["图片",1],["视频",2],["音频",4],["普通文件",8],["其他",16]].map(([label,bit])=><label className="flex items-center gap-1 text-sm" key={bit}><input type="checkbox" checked={Boolean(mask&Number(bit))} onChange={e=>setMask(old=>e.target.checked?old|Number(bit):old&~Number(bit))}/>{label}</label>)}</div><p className="text-xs text-muted-foreground">按媒体类型筛选新发现的记录，不影响已有任务；如需按新筛选条件重新遍历历史，请使用重新扫描历史。</p></fieldset>
 <button className={primary} disabled={!current||!remote||!mask||a.busy}>{current?.remote_id?"保存设置":"保存并启动备份"}</button></form>
 {current?.remote_id&&<div className="space-y-2"><p className="text-sm font-medium">备份状态：{backupState(current)}</p>{backupState(current)==="暂停中"&&<p className="text-xs text-muted-foreground">已关闭新传输，等待当前下载或上传退出；可以恢复或停止备份。</p>}{current.history_scan_complete&&!current.history_backup_complete&&<p className="text-xs text-muted-foreground">历史扫描已完成；仍有未完成、失败、取消或受限媒体。</p>}{backupState(current)==="旧策略部分启用"&&<p className="text-xs text-muted-foreground">旧策略仍按原配置运行，选择暂停或恢复以统一控制。</p>}<div className="flex flex-wrap gap-2">{!["暂停中","已暂停","已停止","停止中","已完成"].includes(backupState(current))&&<button type="button" className={button} disabled={a.busy} onClick={()=>void a.run(()=>changeState(false))}>暂停备份</button>}{!["已启用","停止中","已完成"].includes(backupState(current))&&<button type="button" className={primary} disabled={a.busy} onClick={()=>void a.run(()=>changeState(true))}>{backupState(current)==="已停止"?"重新启动":"恢复备份"}</button>}{!["已停止","停止中","已完成"].includes(backupState(current))&&<button type="button" className={button} disabled={a.busy} onClick={()=>{if(window.confirm("停止备份将取消尚未完成的下载和上传任务，保留本地及云端文件。重新启动不会自动恢复已取消任务。确定停止？"))void a.run(async()=>{await request("chats/"+chat+"/stop","POST");return "已请求停止备份"})}}>停止备份</button>}<button type="button" className={button} disabled={backupState(current)!=="已启用"||!!current.history_scan_complete||a.busy} onClick={()=>void a.run(async()=>{await request("chats/"+chat+"/sync","POST");return "已请求立即扫描"})}>立即扫描</button>{current.desired_state==="running"&&["all","history"].includes(String(current.backup_mode))&&<button type="button" className={button} disabled={a.busy} onClick={()=>{if(window.confirm("重新遍历当前策略范围内的历史消息，不删除已有归档、任务或断点，不自动恢复已取消任务。确定重新扫描？"))void a.run(async()=>{await request("chats/"+chat+"/rescan-history","POST",{confirm:true});return "已请求重新扫描历史，保留现有备份"})}}>重新扫描历史</button>}</div></div>}
 <p className="text-xs text-muted-foreground">暂停仅阻止新任务开始，已领取的文件允许完成；已验证文件仍会安全清理。每群组历史积压达到 500 时等待，降至 200 后恢复；实时发现先持久化，再按容量入队。现有策略的远端不可直接更换。</p>
 {current?.remote_id&&<div className="space-y-2 rounded-lg border border-border p-3"><h3 className="text-sm font-medium">历史扫描状态</h3><p className="text-sm">{scanLabels[String(current.history_scan_state)]||"等待状态更新"}</p>{current.backup_mode!=="new"&&<dl className="grid grid-cols-2 gap-3 text-sm sm:grid-cols-3">{[["历史游标",current.history_before_id??"—"],["本版本或重新扫描后累计遍历消息",current.history_scanned_messages??0],["增量高水位",current.incremental_high_water??0],["检查点更新时间",dateText(current.checkpoint_updated_at)],["计划扫描时间",dateText(current.next_scan_at)],["队列重试时间",dateText(current.scan_retry_at)],["冷却结束",dateText(current.history_cooldown_until_at)]].map(([label,val])=><div key={String(label)} className="min-w-0"><dt className="text-xs text-muted-foreground">{label}</dt><dd className="break-all tabular-nums">{val}</dd></div>)}</dl>}{current.last_scan_error&&<p className="break-all text-sm text-red-600">最近扫描错误：{String(current.last_scan_error)} · {dateText(current.last_scan_error_at)}</p>}<p className="text-xs text-muted-foreground">历史消息总数未知，不估算整体完成百分比。扫描完成不等于所有媒体已上传。</p></div>}
 {chat&&stats.isError&&<p className="text-sm text-muted-foreground">暂时无法读取队列统计</p>}
 {stats.data&&<div className="space-y-2"><h3 className="text-sm font-medium">当前群组任务统计</h3>{stats.data.backpressured&&<p className="text-sm text-muted-foreground">历史扫描等待队列容量：当前积压 {Number(stats.data.history_pending??0)}，降至 {Number(stats.data.history_low_water??200)} 或以下自动恢复。</p>}<div className="grid grid-cols-2 gap-2 sm:grid-cols-4">{[["等待下载","waiting_download"],["正在下载","downloading"],["等待上传","waiting_upload"],["正在上传","uploading"],["等待清理","cleanup"],["已完成","completed"],["失败或受限","failed"],["取消中","cancelling"],["已取消","cancelled"]].map(([label,key])=><div key={key} className="min-w-0 rounded-lg border border-border p-3"><div className="text-xs text-muted-foreground">{label}</div><div className="text-lg font-medium tabular-nums">{Number(stats.data?.[key]||0).toLocaleString()}</div></div>)}</div><p className="text-sm text-muted-foreground">待处理媒体源大小：{(Number(stats.data.pending_bytes||0)/1024**3).toFixed(2)} GiB</p></div>}{a.message}</Card>
}

function Tasks({rows}:{rows:Row[]}){
 const [id,setID]=useState(""),[cancelID,setCancelID]=useState(""),[selected,setSelected]=useState<string[]>([]),a=useAction()
 const [historyID,setHistoryID]=useState(""),[retryID,setRetryID]=useState("")
 const [ignoreSelected,setIgnoreSelected]=useState<string[]>([]),[unignoreID,setUnignoreID]=useState("")
 const delayed=rows.filter(r=>r.state==="retry_wait"&&!!r.next_retry_at&&Date.parse(String(r.next_retry_at))>Date.now())
 const history=useQuery({queryKey:["task-errors",historyID],queryFn:()=>request<Row[]>("tasks/"+historyID+"/errors"),enabled:!!historyID&&rows.some(r=>String(r.id)===historyID),refetchInterval:5000,retry:false})
 const failed=rows.filter(r=>r.can_retry===true||(r.can_retry==null&&r.state!=="cancel_requested"&&r.state!=="blocked"&&(r.state==="cancelled"||r.state==="failed"||r.queue_state==="discarded"||r.queue_state==="cancelled")))
 const cancellable=rows.filter(r=>["discovered","waiting_download","downloading","downloaded","waiting_upload","uploading","verifying","retry_wait","failed"].includes(String(r.state)))
 const retryable=rows.filter(r=>failed.includes(r)||delayed.includes(r))
 const ids=failed.map(r=>String(r.id)),batchIDs=retryable.map(r=>String(r.id)),chosen=selected.filter(i=>batchIDs.includes(i)),limit=50
 const [batchResults,setBatchResults]=useState<{id:string;name:string;reason:string}[]>([])
 const discardable=failed.filter(r=>r.state==="cancelled"&&r.can_discard_partial===true)
 const ignoreable=rows.filter(r=>r.can_ignore===true)
 const ignored=rows.filter(r=>r.state==="excluded")
 const ignoreChosen=ignoreSelected.filter(i=>ignoreable.some(r=>String(r.id)===i))
 if(rows.length===0&&!a.message)return null
 return <Card className="admin-card min-w-0 space-y-3 p-4 sm:p-5"><h2 className="font-medium">失败任务恢复</h2><div className="space-y-2 border-b border-border pb-3"><h3 className="text-sm font-medium">提前重试</h3><div className="flex flex-wrap gap-2"><select className={control} aria-label="选择等待重试任务" value={retryID} onChange={e=>setRetryID(e.target.value)}><option value="">选择等待重试任务</option>{delayed.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.filename)}{r.telegram_message_id?" · "+String(r.chat_title)+" #"+String(r.telegram_message_id):""}</option>)}</select><button className={button} disabled={a.busy||!delayed.some(r=>String(r.id)===retryID)} onClick={()=>void a.run(async()=>{await request("tasks/"+retryID+"/retry","POST");setRetryID("");return "已请求提前执行，实际执行受队列并发限制"})}>立即重试</button></div><p className="text-xs text-muted-foreground">提前执行延迟任务，不绕过群组暂停、服务冷却或分派窗口；不重复创建任务。可在下方批量重试。</p></div><div className="space-y-2 border-b border-border pb-3"><h3 className="text-sm font-medium">错误历史（最近 30 天，最多 50 条）</h3><select className={control} aria-label="选择错误历史任务" value={historyID} onChange={e=>setHistoryID(e.target.value)}><option value="">选择任务</option>{rows.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.filename)}{r.telegram_message_id?" · "+String(r.chat_title)+" #"+String(r.telegram_message_id):""}</option>)}</select>{historyID&&rows.some(r=>String(r.id)===historyID)&&(history.isError?<p className="text-sm">错误历史读取失败</p>:history.isPending?<p className="text-sm">读取中…</p>:history.data?.length?<ul className="max-h-64 space-y-2 overflow-y-auto">{history.data.map(h=><li key={String(h.id)} className="break-all rounded-lg border border-border p-2 text-sm"><p className="text-xs text-muted-foreground">{new Date(String(h.created_at)).toLocaleString()} · {h.stage==="download"?"下载":"上传"}</p><p>{String(h.diagnostic)}</p></li>)}</ul>:<p className="text-xs text-muted-foreground">无已记录错误；旧版本历史不会自动补齐。</p>)}</div><div className="space-y-2 border-b border-border pb-3"><h3 className="text-sm font-medium">取消备份任务</h3><div className="flex flex-wrap gap-2"><select className={control} aria-label="选择待取消任务" value={cancelID} onChange={e=>setCancelID(e.target.value)}><option value="">选择任务</option>{cancellable.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.filename)}{r.telegram_message_id?" · "+String(r.chat_title)+" #"+String(r.telegram_message_id):""}</option>)}</select><button className={button} disabled={!cancellable.some(r=>String(r.id)===cancelID)||a.busy} onClick={()=>void a.run(async()=>{const result=await request<{cancellation_pending?:boolean}>("tasks/"+cancelID+"/cancel","POST");setCancelID("");return result.cancellation_pending?"已请求取消，等待传输退出":"已取消，保留本地与云端文件"})}>取消任务</button></div><p className="text-xs text-muted-foreground">正在传输的任务将请求中断，退出后才允许重试。取消后不会自动重新入队。</p></div><div className="flex flex-wrap gap-2"><select className={control} aria-label="选择失败任务" value={id} onChange={e=>setID(e.target.value)}><option value="">选择任务</option>{failed.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.filename)}{r.telegram_message_id?" · "+String(r.chat_title)+" #"+String(r.telegram_message_id):""}</option>)}</select><button className={primary} disabled={!ids.includes(id)||a.busy} onClick={()=>void a.run(async()=>{await request("tasks/"+id+"/retry","POST");setID("");return "已重新入队"})}>重试</button>{discardable.some(r=>String(r.id)===id)&&<button type="button" className={button} disabled={a.busy} onClick={()=>{if(window.confirm("仅删除未完成的下载断点，之后重试将从头下载。完整文件和云端文件不受影响。确定清理？"))void a.run(async()=>{const result=await request<{removed_bytes:number}>("tasks/"+id+"/discard-partial","POST",{confirm:true});return "已清理下载断点（"+result.removed_bytes.toLocaleString()+" 字节），任务仍为已取消"})}}>清理下载断点</button>}</div><div className="space-y-3 border-t border-border pt-3"><div className="flex flex-wrap items-center justify-between gap-2"><p className="text-sm font-medium">批量重试（失败及等待重试）</p><button type="button" className={button} disabled={a.busy||!batchIDs.length} onClick={()=>setSelected(chosen.length?[]:batchIDs.slice(0,limit))}>{chosen.length?"清除选择":"选择前 "+Math.min(limit,batchIDs.length)+" 项"}</button></div><div className="max-h-52 space-y-1 overflow-y-auto">{retryable.map(r=><label key={String(r.id)} className="flex min-h-11 min-w-0 items-center gap-2 rounded-md px-2 text-sm hover:bg-background"><input type="checkbox" checked={chosen.includes(String(r.id))} disabled={a.busy||(!chosen.includes(String(r.id))&&chosen.length>=limit)} onChange={e=>setSelected(old=>e.target.checked?[...old.filter(i=>batchIDs.includes(i)),String(r.id)]:old.filter(i=>i!==String(r.id)))}/><span className="min-w-0 break-all">{String(r.filename)}{r.telegram_message_id?" · "+String(r.chat_title)+" #"+String(r.telegram_message_id):""} · {delayed.includes(r)?"等待重试":"失败/取消"}</span></label>)}</div><button type="button" className={primary} disabled={a.busy||!chosen.length} onClick={()=>void a.run(async()=>{let ok=0;const rejected:{id:string;name:string;reason:string}[]=[];setBatchResults([]);for(const task of chosen){try{await request("tasks/"+task+"/retry","POST");ok++}catch(e){rejected.push({id:task,name:String(rows.find(r=>String(r.id)===task)?.filename??task),reason:e instanceof Error?e.message:"操作失败"})}}setBatchResults(rejected);setSelected(rejected.map(r=>r.id));return "已接受 "+ok+" 项，未成功 "+rejected.length+" 项"})}>重试选中项（{chosen.length}）</button><p className="text-xs text-muted-foreground">每次最多 50 项，逐个提交重试请求；不删除本地或云端文件。</p>{batchResults.length>0&&<ul className="max-h-48 space-y-1 overflow-y-auto text-sm text-red-500">{batchResults.map(r=><li key={r.id} className="break-all">{r.name}：{r.reason}</li>)}</ul>}</div><div className="space-y-3 border-t border-border pt-3">
 <div className="flex flex-wrap items-center justify-between gap-2"><p className="text-sm font-medium">永久忽略 Telegram 文件</p><button type="button" className={button} disabled={a.busy||!ignoreable.length} onClick={()=>setIgnoreSelected(ignoreChosen.length?[]:ignoreable.slice(0,50).map(r=>String(r.id)))}>{ignoreChosen.length?"清除选择":"选择可忽略项（最多 50）"}</button></div>
 <p className="text-xs text-muted-foreground">仅允许尚未成功下载、没有本地完整文件且未开始云端上传的媒体。永久忽略会取消重试、清理对应本地断点，并让历史同步和实时监听都跳过它；不会删除 Telegram 原消息或 Google Drive 文件。忽略按单个附件生效，不影响同一媒体组中的其他文件。</p>
 {ignoreable.length?<div className="max-h-52 space-y-1 overflow-y-auto">{ignoreable.slice(0,50).map(r=><label key={String(r.id)} className="flex min-h-11 min-w-0 items-center gap-2 rounded-md px-2 text-sm hover:bg-background"><input type="checkbox" checked={ignoreChosen.includes(String(r.id))} disabled={a.busy} onChange={e=>setIgnoreSelected(old=>e.target.checked?[...old.filter(i=>ignoreable.some(x=>String(x.id)===i)),String(r.id)]:old.filter(i=>i!==String(r.id)))}/><span className="min-w-0 break-all">{String(r.filename)}{r.telegram_message_id?" · "+String(r.chat_title)+" #"+String(r.telegram_message_id):""} · {String(r.state)}</span></label>)}</div>:<p className="text-xs text-muted-foreground">当前页面没有符合条件的任务。可先筛选失败任务，再选择需要忽略的文件。</p>}
 <button type="button" className={primary} disabled={a.busy||!ignoreChosen.length} onClick={()=>{if(window.confirm("确定永久忽略选中的 "+ignoreChosen.length+" 个 Telegram 文件？\n\n系统将停止重试并清理对应本地临时文件；Telegram 原消息和其他文件不受影响。"))void a.run(async()=>{const result=await request<{ignored_count:number;cleanup_pending:boolean}>("tasks/ignore","POST",{ids:ignoreChosen.map(Number),confirm:true});setIgnoreSelected([]);return "已永久忽略 "+result.ignored_count+" 项；本地临时文件正在安全清理，后续同步会跳过"})}}>永久忽略选中项（{ignoreChosen.length}）</button>
 {ignored.length>0&&<div className="flex flex-wrap items-center gap-2 border-t border-border pt-3"><label className="text-sm" htmlFor="unignore-task">已忽略记录</label><select id="unignore-task" className={control} value={unignoreID} onChange={e=>setUnignoreID(e.target.value)}><option value="">选择要取消忽略的文件</option>{ignored.map(r=><option key={String(r.id)} value={String(r.id)}>{String(r.filename)} · {String(r.chat_title||"")} #{String(r.telegram_message_id||"")}</option>)}</select><button type="button" className={button} disabled={a.busy||!unignoreID} onClick={()=>{if(window.confirm("取消忽略后，该文件将重新允许手动重试，但不会自动入队。确定继续？"))void a.run(async()=>{await request("tasks/"+unignoreID+"/unignore","POST",{confirm:true});setUnignoreID("");return "已取消忽略；如需继续备份，请手动重试"})}}>取消忽略</button></div>}
</div>{a.message}</Card>
}
