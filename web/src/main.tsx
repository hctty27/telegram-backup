import React,{useState,useEffect} from "react"
import {createRoot} from "react-dom/client"
import {QueryClient,QueryClientProvider,useQuery,useQueryClient} from "@tanstack/react-query"
import {Activity,Archive,Cloud,Database,HardDrive,LayoutDashboard,ListChecks,LogOut,MessagesSquare,Moon,Send,Sun,Users,RefreshCw,ShieldCheck,AlertCircle,Menu,X,Eye,EyeOff,KeyRound,ArrowRight,LoaderCircle,LockKeyhole,Settings} from "lucide-react"
import {Card} from "@/components/ui/card"
import {cn} from "@/lib/utils"
import {AdminControls,useCapabilities,backupState} from "@/components/admin-controls"
import {LiveMonitor} from "@/components/live-monitor"
import {apiFetch} from "@/lib/api"
import "./styles.css"

const client=new QueryClient({defaultOptions:{queries:{retry:false,refetchOnWindowFocus:true}}})
const pages=[{key:"overview",label:"总览",icon:LayoutDashboard},{key:"accounts",label:"Telegram 账号",icon:Users},{key:"chats",label:"群组管理",icon:MessagesSquare},{key:"tasks",label:"任务中心",icon:ListChecks},{key:"archive",label:"媒体归档",icon:Archive},{key:"storage",label:"云存储",icon:Cloud},{key:"settings",label:"系统设置",icon:Settings}] as const
type Page=typeof pages[number]["key"]
type DataPage=Exclude<Page,"settings">
type VersionInfo={service:string;version:string;commit:string;build_time:string;go_version:string;platform:string}
type Overview={accounts:number;chats:number;completed:number;active:number;failed:number;staged_bytes:number;verified_bytes:number}
type Row=Record<string,string|number|boolean|null>
type MediaPage={rows:Row[];total:number}
const columns:Record<Exclude<DataPage,"overview">,[string,string][]>={accounts:[["id","ID"],["display_name","账号"],["enabled","启用"],["service_state","服务状态"],["cooldown_until_at","冷却结束"],["created_at","创建时间"]],chats:[["id","ID"],["title","群组名称"],["peer_kind","类型"],["backup_mode","备份范围"],["backup_state","备份状态"]],tasks:[["filename","文件"],["chat_title","所属群组"],["telegram_message_id","TG 原消息"],["state","状态"],["expected_bytes","大小"],["queue_state","队列状态"],["attempt","尝试次数"],["task_stage","任务阶段"],["last_attempt_at","上次尝试"],["next_retry_at","下次执行"],["last_error","错误"],["updated_at","更新时间"]],archive:[["filename","文件"],["chat_title","所属群组"],["state","状态"],["expected_bytes","大小"],["updated_at","更新时间"]],storage:[["name","存储名称"],["kind","类型"],["enabled","启用"],["service_state","服务状态"],["cooldown_until_at","冷却结束"]]}
function bytes(n:number){if(!Number.isFinite(n)||n<0)return "—";if(n===0)return "0 B";const unit=["B","KiB","MiB","GiB","TiB"];const i=Math.min(4,Math.floor(Math.log(n)/Math.log(1024)));return (n/1024**i).toFixed(i?1:0)+" "+unit[i]}
async function load<T,>(page:Page|"version",signal:AbortSignal,params?:URLSearchParams):Promise<T>{
 const res=await apiFetch(page+(params?"?"+params.toString():""),{signal})
 if(!res.ok)throw new Error(res.status===401?"登录已过期":"接口暂不可用（"+res.status+"）")
 return res.json()
}
const states:Record<string,string>={pending:"等待处理",discovered:"待下载",waiting_download:"待下载（已入队）",waiting_upload:"待上传",queued:"已入队",available:"等待执行",scheduled:"已调度",retryable:"等待重试",running:"执行中",downloading:"下载中",downloaded:"下载完成",uploading:"上传中",uploaded:"上传完成",verifying:"校验中",verified:"已校验",cleanup:"等待清理",cleanup_pending:"等待清理",retry_wait:"等待重试",completed:"已完成",failed:"失败",discarded:"失败（已终止）",cancel_requested:"取消中",cancelled:"已取消",excluded:"已忽略",blocked:"受限"}
function Status({value:v}:{value:Row[string]}){const raw=String(v??"");const color=/^(failed|discarded|blocked)$/.test(raw)?"text-red-600 dark:text-red-400 bg-red-500/10":/^(completed|verified)$/.test(raw)?"text-emerald-700 dark:text-emerald-400 bg-emerald-500/10":/^(running|downloading|uploading|verifying)$/.test(raw)?"text-primary bg-blue-500/10":"text-muted-foreground bg-background";return <span title={raw} className={cn("inline-flex max-w-full break-all rounded-md px-2 py-1 text-xs font-medium",color)}>{states[raw]||raw||"—"}</span>}
function Cell({field,v,row,onSource}:{field:string;v:Row[string];row?:Row;onSource?:(id:string)=>void}){if(field==="telegram_message_id"&&row&&v!=null)return <div className="space-y-1 whitespace-normal"><div className="flex flex-wrap gap-2"><span>#{String(v)}</span>{safeMessageLink(row.message_link)&&<a className="text-primary underline" href={String(row.message_link)} target="_blank" rel="noopener noreferrer">TG 原消息</a>}{onSource&&<button className="text-primary underline" onClick={()=>onSource(String(row.id))}>消息详情</button>}</div><p className="text-xs text-muted-foreground">{value("sent_at",row.sent_at)}</p></div>;if(field==="queue_state"&&v==="cancelled"&&row?.state==="failed")return <span className="text-red-600 dark:text-red-400 text-xs" title="自动重试已终止；可修复原因后手动重试">自动重试已终止</span>;const label=field==="attempt"&&v!=null&&row?.max_attempts!=null?String(v)+" / "+String(row.max_attempts):value(field,v);return field==="state"||field==="queue_state"?<Status value={v}/>:<span title={label}>{label}</span>}
function value(key:string,v:Row[string]){if(v===null||v===undefined)return "—";if(key==="service_state")return ({ready:"可用",disabled:"已禁用",telegram_auth_required:"需要重新授权",telegram_rate_limit:"Telegram 限流",telegram_network:"Telegram 网络冷却",DRIVE_RATE_LIMIT:"Drive 限流",DRIVE_AUTHORIZATION:"Drive 授权异常",DRIVE_QUOTA:"Drive 容量不足",DRIVE_NETWORK:"Drive 网络冷却"} as Record<string,string>)[String(v)]||String(v);if(key==="task_stage")return ({media_download:"下载",media_upload:"上传",media_cleanup:"清理"} as Record<string,string>)[String(v)]||String(v);if(key==="backup_mode")return ({all:"历史 + 新消息",new:"仅新消息",history:"仅历史消息"} as Record<string,string>)[String(v)]||String(v);if(key.endsWith("_bytes"))return bytes(Number(v));if(key.endsWith("_at"))return new Date(String(v)).toLocaleString();if(typeof v==="boolean")return v?"已启用":"未启用";return String(v)}
function safeMessageLink(v:Row[string]){return typeof v==="string"&&/^https:\/\/t\.me\/c\/[1-9][0-9]*\/[1-9][0-9]*(?:\?single)?$/.test(v)}
function TaskSource({id,close}:{id:string;close:()=>void}){
 const q=useQuery({queryKey:["task-source",id],queryFn:async({signal})=>{const r=await apiFetch("tasks/"+id+"/source",{signal});if(!r.ok)throw new Error("消息详情读取失败");return r.json() as Promise<MediaPage>},refetchInterval:5000})
 const rows=q.data?.rows||[],current=rows.find(r=>String(r.id)===id)
 return <Card className="min-w-0 space-y-3 p-4"><div className="flex items-center justify-between gap-2"><h2 className="font-medium">TG 消息详情</h2><button className="record-control" onClick={close}>关闭</button></div>{q.isError?<p role="alert">消息详情读取失败</p>:q.isPending?<p>正在读取…</p>:!current?<p>任务不存在或已被移除。</p>:<><p className="break-all text-sm">{String(current.account_name||current.account_id)} · {String(current.chat_title)} · #{String(current.telegram_message_id)} · {value("sent_at",current.sent_at)}</p>{safeMessageLink(current.message_link)?<a className="text-primary underline" href={String(current.message_link)} target="_blank" rel="noopener noreferrer">打开 Telegram 原消息</a>:<p className="text-xs text-muted-foreground">该会话不支持消息链接，请按群组和发送时间定位。</p>}<div className="whitespace-pre-wrap break-all rounded-lg border border-border p-3 text-sm">{current.message_text==null?"旧任务未记录消息正文":String(current.message_text)||"无正文"}</div><h3 className="text-sm font-medium">{current.grouped_id&&current.grouped_id!=="0"?"媒体组":"同一消息"} · 已发现 {q.data?.total||0} 个文件 · 已完成 {rows.filter(r=>r.state==="completed").length}{(q.data?.total||0)>rows.length?"（仅展示前 100 项）":""}</h3><div className="space-y-2">{rows.map(r=><div key={String(r.id)} className="rounded-lg border border-border p-2 text-sm"><div className="flex flex-wrap items-center justify-between gap-2"><span className="min-w-0 break-all">{String(r.filename)}{String(r.id)===id?"（当前任务）":""}</span><Status value={r.state}/></div><p className="break-all text-xs text-muted-foreground">消息 #{String(r.telegram_message_id)} · {value("expected_bytes",r.expected_bytes)}{r.last_error?" · "+String(r.last_error):""}</p>{safeMessageLink(r.message_link)&&<a className="text-primary underline" href={String(r.message_link)} target="_blank" rel="noopener noreferrer">查看原消息</a>}</div>)}</div><p className="text-xs text-muted-foreground">仅展示已发现媒体，未扫描或被策略过滤的附件不计入统计。重试仍通过任务中心执行。</p></>}</Card>
}
function DataView({page}:{page:DataPage}){
 const caps=useCapabilities()
 const [sourceID,setSourceID]=useState("")
 const [search,setSearch]=useState(""),[filter,setFilter]=useState(""),[offset,setOffset]=useState(0),[pageSize,setPageSize]=useState(25)
 const serverPage=page!=="overview"
 const [querySearch,setQuerySearch]=useState("")
 useEffect(()=>{const t=setTimeout(()=>setQuerySearch(search.trim()),250);return ()=>clearTimeout(t)},[search])
 const q=useQuery({queryKey:serverPage?[page,querySearch,filter,offset,pageSize]:[page],queryFn:({signal})=>load<Overview|Row[]|MediaPage>(page,signal,serverPage?new URLSearchParams({limit:String(pageSize),offset:String(offset*pageSize),search:querySearch,state:filter}):undefined),refetchInterval:5000,placeholderData:previous=>previous})
 const mediaPage=serverPage?q.data as MediaPage|undefined:undefined
 useEffect(()=>{if(mediaPage&&!q.isPlaceholderData){const last=Math.max(0,Math.ceil(mediaPage.total/pageSize)-1);if(offset>last)setOffset(last)}},[mediaPage,q.isPlaceholderData,offset,pageSize])
 if(q.isPending)return <div role="status" className="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4">{Array.from({length:4},(_,i)=><div key={i} className="h-32 animate-pulse rounded-xl border border-border bg-card"/>)}</div>
 if(q.isError)return <Card className="flex items-center gap-3 p-6"><AlertCircle className="size-5 text-red-500"/><div><p className="font-medium">{q.error.message}</p><button className="mt-2 text-sm text-primary" onClick={()=>void q.refetch()}>重试连接</button></div></Card>
 if(page==="overview"){
  const d=q.data as Overview
  const cards=[{label:"已归档文件",n:d.completed,icon:Archive,sub:"已完成完整归档"},{label:"云端备份",n:bytes(d.verified_bytes),icon:Cloud,sub:"已完成媒体的源文件大小"},{label:"启用备份群组",n:d.chats,icon:MessagesSquare,sub:d.accounts+" 个 Telegram 账号"},{label:"活跃任务",n:d.active,icon:Activity,sub:d.failed+" 个失败或受限任务"}]
  return <div className="space-y-5"><div className="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4">{cards.map(c=><Card key={c.label} className="min-w-0 p-3 sm:p-5"><div className="flex items-center justify-between gap-1 text-xs text-muted-foreground sm:text-sm"><span className="min-w-0">{c.label}</span><c.icon className="size-4 shrink-0"/></div><div className="mt-3 break-words text-xl font-semibold tracking-tight tabular-nums sm:text-3xl">{c.n}</div><p className="mt-2 text-xs text-muted-foreground">{c.sub}</p></Card>)}</div><div className="grid gap-4 lg:grid-cols-2"><Card className="p-5"><div className="flex items-center gap-2 font-medium"><HardDrive className="size-4"/>暂存文件</div><p className="mt-4 text-3xl font-semibold tabular-nums">{bytes(d.staged_bytes)}</p><p className="mt-2 text-sm text-muted-foreground">数据库记录的暂存大小，不代表整块磁盘使用量。</p></Card><Card className="p-5"><div className="flex items-center gap-2 font-medium"><Database className="size-4"/>数据库连接</div><p className="mt-4 flex items-center gap-2 text-sm"><span className="size-2 rounded-full bg-emerald-500"/>查询正常</p><p className="mt-2 text-sm text-muted-foreground">每 5 秒刷新；后台任务状态以数据库记录为准。</p></Card></div><LiveMonitor enabled={!!caps.data?.workers_enabled}/><Card className="p-5"><div className="flex gap-3"><ShieldCheck className="mt-0.5 size-5 text-primary"/><div><p className="font-medium">{caps.data?.workers_enabled?"自动备份已启用":"只读模式"}</p><p className="mt-1 text-sm leading-relaxed text-muted-foreground">{caps.data?.workers_enabled?"已授权且启用策略的群组接收实时媒体事件，并定时扫描补偿；云端校验成功后才清理本地缓存。":"工作引擎未启用，当前不会自动传输或删除文件。"}</p></div></div></Card></div>
 }
 const rows=(serverPage?(mediaPage?.rows||[]):q.data as Row[]).map(row=>page==="chats"?{...row,backup_state:backupState(row)} as Row:row), fields=columns[page]
 const stateField=page==="tasks"||page==="archive"?"state":page==="chats"?"backup_state":page==="accounts"||page==="storage"?"enabled":""
 const choices=page==="archive"?["completed"]:page==="tasks"?["discovered","waiting_download","downloading","downloaded","waiting_upload","uploading","verifying","cleanup_pending","retry_wait","failed","blocked","cancel_requested","cancelled","excluded"]:page==="chats"?["未配置","已启用","暂停中","已暂停","停止中","已停止","已完成","旧策略部分启用"]:["true","false"]
 const filtered=rows
 const total=serverPage?(mediaPage?.total||0):filtered.length
 const totalPages=Math.max(1,Math.ceil(total/pageSize)), current=serverPage?offset:Math.min(offset,totalPages-1)
 const visible=serverPage?rows:filtered.slice(current*pageSize,(current+1)*pageSize)
 const fieldLabel=(raw:string)=>stateField==="enabled"?(raw==="true"?"已启用":"未启用"):(states[raw]||raw)
 return <div className="space-y-5">{!q.isPlaceholderData&&<AdminControls page={page} rows={rows}/>}{page==="tasks"&&<LiveMonitor enabled={!!caps.data?.workers_enabled}/>} {page==="tasks"&&sourceID&&<TaskSource id={sourceID} close={()=>setSourceID("")}/>}<Card className="min-w-0 overflow-hidden">
 <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border p-4 sm:p-5"><h2 className="font-medium">{pages.find(p=>p.key===page)?.label}</h2><span className="text-xs text-muted-foreground">{serverPage?(q.isPlaceholderData?"正在查询…":"匹配 "+total.toLocaleString()+" 条 · 全库查询"):"最近 "+rows.length+" 条 · 匹配 "+filtered.length+" 条"}</span></div>
 <div className="grid gap-2 border-b border-border p-4 sm:flex sm:flex-wrap sm:items-center">
 <label className="min-w-0 flex-1"><span className="sr-only">搜索记录</span><input className="record-control w-full" type="search" placeholder={page==="chats"?"搜索群组名称":page==="accounts"?"搜索账号备注":page==="storage"?"搜索云存储名称":page==="tasks"?"搜索文件、群组、消息 ID 或正文":"搜索文件名或群组"} maxLength={128} value={search} onChange={e=>{setSearch(e.target.value);setOffset(0)}}/></label>
 {stateField&&<label><span className="sr-only">筛选状态</span><select className="record-control w-full sm:w-auto" value={filter} onChange={e=>{setFilter(e.target.value);setOffset(0)}}><option value="">全部状态</option>{choices.map(c=><option key={c} value={c}>{fieldLabel(c)}</option>)}{filter&&!choices.includes(filter)&&<option value={filter}>{fieldLabel(filter)}</option>}</select></label>}
 <button className="record-control" onClick={()=>{setSearch("");setFilter("");setOffset(0)}} disabled={!search&&!filter}>重置筛选</button>
 </div>
 <div className="hidden overflow-x-auto lg:block"><table className="w-full whitespace-nowrap text-left text-sm"><thead className="border-b border-border bg-background text-muted-foreground"><tr>{fields.map(([key,label])=><th scope="col" className="px-4 py-3 font-medium" key={key}>{label}</th>)}</tr></thead><tbody>{visible.map(row=><tr className="border-b border-border last:border-0 hover:bg-background" key={String(row.id)}>{fields.map(([key])=><td className="max-w-80 truncate px-4 py-3" key={key}><Cell field={key} v={row[key]} row={row} onSource={setSourceID}/></td>)}</tr>)}</tbody></table></div>
 <div className="divide-y divide-border lg:hidden" data-testid="mobile-records">{visible.map(row=><article key={String(row.id)} className="min-w-0 space-y-3 p-4"><h3 className="break-all text-sm font-semibold">{value(fields[0][0],row[fields[0][0]])}</h3><dl className="grid grid-cols-2 gap-x-3 gap-y-3">{fields.slice(1).map(([key,label])=><div key={key} className={cn("min-w-0",key==="last_error"&&"col-span-2")}><dt className="text-xs text-muted-foreground">{label}</dt><dd className="mt-1 break-all text-sm"><Cell field={key} v={row[key]} row={row} onSource={setSourceID}/></dd></div>)}</dl></article>)}</div>
 {visible.length===0&&<div className="flex flex-col items-center gap-2 px-4 py-12 text-center text-muted-foreground"><Archive className="size-8 opacity-50"/><p className="text-sm">{search||filter?"没有匹配的记录":"暂无记录"}</p><p className="text-xs">{search||filter?"请修改搜索或状态筛选。":"完成相关配置或等待后台产生记录。"}</p></div>}
 <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border p-3 sm:p-4"><span className="text-xs text-muted-foreground">{visible.length?current*pageSize+1:0}–{visible.length?current*pageSize+visible.length:0} / {total.toLocaleString()}{serverPage?"（全库匹配）":"（当前返回记录）"}</span><div className="flex flex-wrap items-center gap-2"><label><span className="sr-only">每页记录数</span><select className="record-control" value={pageSize} onChange={e=>{setPageSize(Number(e.target.value));setOffset(0)}}>{[10,25,50].map(n=><option key={n} value={n}>{n} 条/页</option>)}</select></label><button className="record-control" disabled={current===0||q.isPlaceholderData} onClick={()=>setOffset(current-1)}>上一页</button><span className="text-xs tabular-nums">{current+1}/{totalPages}</span><button className="record-control" disabled={current+1>=totalPages||q.isPlaceholderData} onClick={()=>setOffset(current+1)}>下一页</button></div></div></Card></div>
}
function AdmissionEditor({data,onSaved}:{data:Row;onSaved:()=>void}){
 const [global,setGlobal]=useState(String(data.download_window)),[perChat,setPerChat]=useState(String(data.chat_download_window)),[age,setAge]=useState(String(data.history_priority_age_seconds))
 const [busy,setBusy]=useState(false),[notice,setNotice]=useState("")
 const g=Number(global),c=Number(perChat),a=Number(age)
 const valid=Number.isInteger(g)&&g>=2&&g<=64&&Number.isInteger(c)&&c>=1&&c<=g&&Number.isInteger(a)&&a>=60&&a<=3600
 async function save(){
  if(!valid||busy)return
  setBusy(true);setNotice("")
  try{
   const res=await apiFetch("settings/admission",{method:"PUT",headers:{"Content-Type":"application/json"},body:JSON.stringify({download_window:g,chat_download_window:c,history_priority_age_seconds:a})})
   if(!res.ok)throw new Error("保存失败（"+res.status+"）")
   setNotice("调度设置已保存，下一轮调度生效");onSaved()
  }catch(e){setNotice(e instanceof Error?e.message:"保存失败")}finally{setBusy(false)}
 }
 return <Card className="min-w-0 space-y-3 p-4 sm:p-5"><h2 className="font-medium">在线调度设置</h2><p className="text-xs text-muted-foreground">保存后下一轮任务分派读取新值，不重排已入队任务，不修改实际传输并发或磁盘限制。</p><form className="grid gap-3 sm:grid-cols-3" onSubmit={e=>{e.preventDefault();void save()}}>{[{label:"全局下载窗口",v:global,set:setGlobal,min:2,max:64},{label:"单群组下载窗口",v:perChat,set:setPerChat,min:1,max:Math.max(1,g||1)},{label:"历史提权等待（秒）",v:age,set:setAge,min:60,max:3600}].map(f=><label className="grid min-w-0 gap-1 text-sm" key={f.label}>{f.label}<input aria-label={f.label} className="record-control w-full" type="number" value={f.v} onChange={e=>f.set(e.target.value)} min={f.min} max={f.max} step={1} required disabled={busy}/></label>)}<div className="flex flex-wrap gap-2 sm:col-span-3"><button className="min-h-11 rounded-lg bg-blue-600 px-3 py-2 text-sm font-medium text-white disabled:opacity-50" disabled={!valid||busy}>保存调度设置</button><button type="button" className="record-control" disabled={busy} onClick={()=>{setGlobal(String(data.download_window));setPerChat(String(data.chat_download_window));setAge(String(data.history_priority_age_seconds));setNotice("")}}>恢复当前值</button></div></form>{notice&&<p role="status" className="text-sm">{notice}</p>}</Card>
}
function SystemSettings(){
 const caps=useCapabilities()
 const q=useQuery({queryKey:["settings"],queryFn:({signal})=>load<Row>("settings",signal),enabled:caps.data?.workers_enabled===true,staleTime:60000})
 const d=q.data
 const sections=[
  {title:"传输与调度",items:[["下载并发",d?.download_workers,""],["上传并发",d?.upload_workers,""],["扫描并发",d?.scan_workers,""],["清理并发",d?.cleanup_workers,""],["调度间隔",d?.scheduler_interval_seconds," 秒"],["最大任务尝试次数",d?.max_attempts," 次"],["全局下载队列窗口",d?.download_window," 个"],["单群组下载窗口",d?.chat_download_window," 个"],["历史任务提权等待",d?.history_priority_age_seconds," 秒"]]},
  {title:"故障与重试保护",items:[["单群组延迟下载上限",d?.chat_delayed_download_limit," 个"],["下载无进度超时",d?.download_idle_seconds," 秒"],["上传无进度超时",d?.upload_idle_seconds," 秒"]]},
  {title:"磁盘保护",items:[["缓存上限",d?bytes(Number(d.cache_bytes)):null,""],["最低保留空间",d?bytes(Number(d.reserve_bytes)):null,""],["已验证后才清理",d?.cleanup_verified_only===true?"开启":"—",""]]},
  {title:"历史扫描背压",items:[["高水位",d?.history_high_water," 个"],["低水位",d?.history_low_water," 个"]]}
 ]
 return <div className="space-y-4"><Card className="min-w-0 space-y-2 p-4 sm:p-5"><h2 className="font-medium">当前运行配置</h2><p className="text-sm text-muted-foreground">显示当前进程及数据库调度配置。下载分派参数可在线修改；磁盘与下载、上传并发需修改部署环境变量并重建应用容器。</p>{caps.isError||caps.data?.workers_enabled===false?<p role="status" className="text-sm text-muted-foreground">工作引擎未启用或不可用，无法读取运行配置。</p>:q.isError?<p role="alert" className="text-sm text-muted-foreground">配置读取失败 <button className="text-primary" onClick={()=>void q.refetch()}>重试</button></p>:!d?<p role="status" className="text-sm text-muted-foreground">正在读取运行配置…</p>:null}</Card>{d&&<AdmissionEditor data={d} onSaved={()=>void q.refetch()}/>} {d&&sections.map(section=><Card key={section.title} className="min-w-0 space-y-3 p-4 sm:p-5"><h2 className="font-medium">{section.title}</h2><dl className="grid grid-cols-2 gap-3 sm:grid-cols-3">{section.items.map(([label,v,suffix])=><div key={String(label)} className="min-w-0 rounded-lg border border-border p-3"><dt className="text-xs text-muted-foreground">{label}</dt><dd className="mt-1 break-words text-lg font-semibold tabular-nums">{v==null?"—":String(v)+suffix}</dd></div>)}</dl></Card>)}<Card className="min-w-0 space-y-2 p-4 sm:p-5"><h2 className="font-medium">部署说明</h2><p className="break-words text-sm text-muted-foreground">TGB_CACHE_GIB：缓存容量；TGB_MIN_FREE_GIB：最低保留空间；TGB_DOWNLOAD_WORKERS / TGB_UPLOAD_WORKERS：下载及上传并发（1–16）。请修改部署配置后重新创建应用容器。令牌、数据库密码和加密密钥不在控制台展示。</p></Card></div>
}
function readPage():Page{const key=window.location.hash.slice(1);return pages.some(p=>p.key===key)?key as Page:"overview"}
function readTheme(){try{const v=localStorage.getItem("tgb-theme");if(v==="dark"||v==="light")return v==="dark"}catch{}return window.matchMedia("(prefers-color-scheme: dark)").matches}
type LoginScreenProps={auth:"checking"|"signed-out"|"unavailable";theme:React.ReactNode;draft:string;busy:boolean;error:string;onDraft:(value:string)=>void;onLogin:()=>void;onRetry:()=>void}
function LoginScreen({auth,theme,draft,busy,error,onDraft,onLogin,onRetry}:LoginScreenProps){
 const [visible,setVisible]=useState(false)
 useEffect(()=>{if(busy||auth!=="signed-out")setVisible(false)},[busy,auth])
 return <main className="login-shell login-page">
  <div className="login-theme absolute">{theme}</div>
  <div className="login-content">
   <header className="login-brand"><span className="login-logo"><Send aria-hidden="true" size={23}/></span><span>TelegramBackup</span></header>
   <section className="login-card" aria-labelledby="login-heading">
    <div className="login-heading">
     <span className="login-eyebrow"><span aria-hidden="true"/>自托管控制台</span>
     <h1 id="login-heading">{auth==="unavailable"?"暂时无法连接":"欢迎回来"}</h1>
     <p>{auth==="unavailable"?"请检查服务连接后重试。":"登录以管理你的 Telegram 备份。"}</p>
    </div>
    {auth==="checking"?<div className="login-status" role="status"><LoaderCircle className="animate-spin" size={20} aria-hidden="true"/>正在验证登录状态…</div>:auth==="unavailable"?<button className="login-submit" type="button" onClick={onRetry}><RefreshCw size={17} aria-hidden="true"/>重试连接</button>:<form className="login-form" onSubmit={e=>{e.preventDefault();onLogin()}}>
     <label htmlFor="token">管理令牌</label>
     <div className="login-input-wrap"><KeyRound size={18} className="login-key" aria-hidden="true"/>
      <input id="token" name="admin-token" type={visible?"text":"password"} autoComplete="current-password" autoCapitalize="none" spellCheck={false} required minLength={8} disabled={busy} aria-invalid={!!error} aria-describedby={error?"login-error":"login-hint"} value={draft} onChange={e=>onDraft(e.target.value)} placeholder="请输入管理令牌"/>
      <button type="button" className="login-reveal" disabled={busy} aria-label={visible?"隐藏令牌":"显示令牌"} onClick={()=>setVisible(v=>!v)}>{visible?<EyeOff size={18}/>:<Eye size={18}/>}</button>
     </div>
     <p id="login-hint" className="login-hint">使用服务器配置的 <code>TGB_ADMIN_TOKEN</code></p>
     {error&&<p className="login-error" role="alert" id="login-error"><AlertCircle size={16} aria-hidden="true"/>{error}</p>}
     <button type="submit" disabled={busy} className="login-submit">{busy?<LoaderCircle className="animate-spin" size={18} aria-hidden="true"/>:null}{busy?"正在登录…":"进入控制台"}{!busy&&<ArrowRight size={18} aria-hidden="true"/>}</button>
    </form>}
    <div className="login-security"><LockKeyhole size={15} aria-hidden="true"/><span>会话通过 Cookie 保存，请使用可信 HTTPS 连接。</span></div>
   </section>
   <footer className="login-footer">TelegramBackup <span aria-hidden="true">·</span> 自托管备份</footer>
  </div>
 </main>
}
function App(){
 const [page,setPage]=useState<Page>(readPage),[auth,setAuth]=useState<"checking"|"signed-in"|"signed-out"|"unavailable">("checking"),[draft,setDraft]=useState(""),[menuOpen,setMenuOpen]=useState(false)
 const [dark,setDark]=useState(readTheme)
 const qc=useQueryClient()
 function navigate(next:Page){setPage(next);window.location.hash=next;setMenuOpen(false)}
 useEffect(()=>{const onHash=()=>{setPage(readPage());setMenuOpen(false)};window.addEventListener("hashchange",onHash);return ()=>window.removeEventListener("hashchange",onHash)},[])
 const [busy,setBusy]=useState(false),[authError,setAuthError]=useState("")
 const reset=()=>{setAuth("signed-out");navigate("overview");qc.clear()}
 async function check(){
  setAuth("checking")
  try{const r=await apiFetch("auth/session");setAuth(r.ok?"signed-in":r.status===401?"signed-out":"unavailable")}catch{setAuth("unavailable")}
 }
 useEffect(()=>{const expired=()=>{setAuth("signed-out");setPage("overview");window.location.hash="overview";setMenuOpen(false);qc.clear()};window.addEventListener("tgb-session-expired",expired);void check();return ()=>window.removeEventListener("tgb-session-expired",expired)},[qc])
 async function signIn(){
  if(busy)return;setBusy(true);setAuthError("")
  try{const r=await apiFetch("auth/login",{method:"POST",headers:{Authorization:"Bearer "+draft.trim()}});setDraft("");if(!r.ok){setAuthError(r.status===401?"管理令牌无效":r.status===429?"登录尝试过多，请稍后重试":"登录服务暂不可用");return};const s=await apiFetch("auth/session");if(!s.ok){setAuthError("无法保存登录会话，请使用 HTTPS 或检查 Cookie 设置");return};qc.clear();setAuth("signed-in")}catch{setAuthError("连接失败，请重试")}finally{setBusy(false)}
 }
 async function signOut(){
  if(busy)return;setBusy(true);setAuthError("")
  try{const r=await apiFetch("auth/logout",{method:"POST"});if(!r.ok)throw new Error();reset()}catch{setAuthError("退出失败，请重试")}finally{setBusy(false)}
 }
 const version=useQuery({queryKey:["version"],queryFn:({signal})=>load<VersionInfo>("version",signal),enabled:auth==="signed-in",staleTime:60000})
 useEffect(()=>{document.documentElement.classList.toggle("dark",dark)},[dark])
 const theme=<button aria-label="切换主题" className="icon-button rounded-lg border border-border bg-card" onClick={()=>{const next=!dark;setDark(next);try{localStorage.setItem("tgb-theme",next?"dark":"light")}catch{}}}>{dark?<Sun className="size-4"/>:<Moon className="size-4"/>}</button>
 if(auth!=="signed-in")return <LoginScreen auth={auth} theme={theme} draft={draft} busy={busy} error={authError} onDraft={setDraft} onLogin={()=>void signIn()} onRetry={()=>void check()}/>
 return <div className="app-shell min-h-dvh lg:grid lg:grid-cols-[230px_minmax(0,1fr)]">
 <aside className="min-w-0 border-b border-border bg-card lg:sticky lg:top-0 lg:h-dvh lg:overflow-y-auto lg:border-b-0 lg:border-r">
  <div className="flex min-w-0 items-center gap-3 px-4 py-3 md:p-5">
   <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-blue-600 text-white"><Send className="size-4"/></span>
   <div className="min-w-0 flex-1"><p className="break-words text-sm font-semibold tracking-tight">TelegramBackup</p><p className="text-xs text-muted-foreground">自托管控制台</p></div>
   <button type="button" aria-label={menuOpen?"关闭导航":"打开导航"} aria-expanded={menuOpen} aria-controls="main-navigation" className="icon-button rounded-lg border border-border lg:hidden" onClick={()=>setMenuOpen(v=>!v)}>{menuOpen?<X className="size-5"/>:<Menu className="size-5"/>}</button>
  </div>
  <nav id="main-navigation" className={cn("flex-col gap-1 px-3 pb-3 lg:flex lg:pt-4",menuOpen?"flex":"hidden")} aria-label="主导航">
   {pages.map(p=><button key={p.key} aria-current={page===p.key?"page":undefined} onClick={()=>navigate(p.key)} className={cn("flex min-h-11 items-center gap-2.5 rounded-lg px-3 py-2.5 text-left text-sm text-muted-foreground hover:bg-background",page===p.key&&"bg-blue-500/10 font-medium text-primary ring-1 ring-blue-500/20")}><p.icon className="size-4 shrink-0"/>{p.label}</button>)}
  </nav>
 </aside>
 <main className="min-w-0">
  <header className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b border-border bg-card px-3 py-3 sm:px-5 md:px-8">
   <div className="min-w-0 flex-1 break-words text-sm text-muted-foreground"><span className="hidden sm:inline">工作空间 / </span><span className="text-foreground">{pages.find(p=>p.key===page)?.label}</span></div>
   <div className="flex shrink-0 gap-1.5 sm:gap-2">{theme}<button aria-label="刷新数据" className="icon-button rounded-lg border border-border" onClick={()=>void qc.invalidateQueries()}><RefreshCw className="size-4"/></button><button aria-label="退出" className="icon-button rounded-lg border border-border" disabled={busy} onClick={()=>void signOut()}><LogOut className="size-4"/></button></div>
  </header>
  <div className="mx-auto min-w-0 max-w-7xl space-y-4 p-3 sm:p-5 md:p-8"><div><h1 className="text-xl font-semibold tracking-tight sm:text-2xl">{pages.find(p=>p.key===page)?.label}</h1><p className="mt-1 text-sm text-muted-foreground">{{overview:"查看备份运行状态与磁盘保护",accounts:"管理 Telegram 授权及账号",chats:"配置备份范围、查看状态并控制群组备份",tasks:"查看传输进度、任务所属群组及失败记录",archive:"查找已发现的媒体归档记录",storage:"配置与测试云端备份目标",settings:"查看生效的运行参数与版本信息"}[page]}</p></div>{authError&&<p role="alert" className="text-sm text-red-500">{authError}</p>}{page==="settings"?<SystemSettings/>:<DataView key={page} page={page}/>}{(page==="overview"||page==="settings")&&<Card className="min-w-0 p-4 sm:p-5"><h2 className="font-medium">版本信息</h2>{version.data?<dl className="mt-3 grid grid-cols-1 gap-3 text-sm sm:grid-cols-2 xl:grid-cols-3">{[["版本",version.data.version],["Git Commit",version.data.commit],["构建时间",version.data.build_time?new Date(version.data.build_time).toLocaleString():"未记录"],["Go 版本",version.data.go_version],["运行平台",version.data.platform]].map(([label,val])=><div key={label} className="min-w-0"><dt className="text-xs text-muted-foreground">{label}</dt><dd className="mt-1 break-all font-mono">{val}</dd></div>)}</dl>:<p className="mt-2 text-sm text-muted-foreground">{version.isError?"版本信息暂不可用":"正在读取版本信息"}</p>}</Card>}</div>
 </main></div>
}
createRoot(document.getElementById("root")!).render(<React.StrictMode><QueryClientProvider client={client}><App/></QueryClientProvider></React.StrictMode>)
