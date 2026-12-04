import assert from "node:assert/strict";
import {createRequire} from "node:module";
import {join} from "node:path";
const dir=process.env.TGB_PLAYWRIGHT_DIR;
assert.ok(dir,"Set TGB_PLAYWRIGHT_DIR to the isolated playwright installation");
const {chromium,webkit,devices}=createRequire(join(dir,"package.json"))("playwright");
const token="browser-smoke-test-token-not-for-production";
const long="非常长的群组名称".repeat(18)+"_"+"x".repeat(160);
const account={id:"1",display_name:long,enabled:true,created_at:"2026-01-01T00:00:00Z"};
const group={id:"2",title:long,peer_kind:"channel",enabled:true,remote_id:"4",scan_interval_seconds:300,download_enabled:true,upload_enabled:true};
const task={id:"3",filename:long+".mp4",state:"failed",expected_bytes:1234567890,queue_state:"discarded",attempt:10,last_error:long,updated_at:"2026-01-01T00:00:00Z"};
const remote={id:"4",name:"drive",kind:"drive",enabled:true};
const disk={staged_bytes:1024,free_bytes:10737418240,quota_bytes:10737418240,reserve_bytes:5368709120,promised_bytes:1024,available_bytes:5368709120};
const overview={accounts:1,chats:1,completed:1200,active:1,failed:1,staged_bytes:1024,verified_bytes:1234567890123};
const version={service:"telegram-backup",version:"main-123456789abc",commit:"123456789abcdef0123456789abcdef012345678",build_time:"2026-11-28T00:00:00Z",go_version:"go1.27.4",platform:"linux/amd64"};
const settings={workers_enabled:true,cache_bytes:10737418240,reserve_bytes:5368709120,download_workers:2,upload_workers:2,scan_workers:1,cleanup_workers:1,scheduler_interval_seconds:15,max_attempts:10,history_high_water:500,history_low_water:200,download_window:8,chat_download_window:4,history_priority_age_seconds:300,cleanup_verified_only:true};
const fixtures={version,overview,settings,accounts:[account],chats:[group],tasks:[task],archive:[{...task,state:"completed"}],storage:[remote],capabilities:{workers_enabled:true,google_oauth:true}};
const cases=[
 ["compact 320px",chromium,{viewport:{width:320,height:720},isMobile:true,hasTouch:true}],
 ["iPhone Safari emulation",webkit,{...devices["iPhone 13"]}],
 ["Android Chrome emulation",chromium,{...devices["Pixel 7"]}],
 ["iPad WebKit emulation",webkit,{...devices["iPad Mini"]}],
 ["Desktop Chromium",chromium,{viewport:{width:1440,height:900}}],
];
async function noOverflow(page,label){
 const metrics=await page.evaluate(()=>({width:document.documentElement.clientWidth,scroll:document.documentElement.scrollWidth,body:document.body.scrollWidth}));
 assert.ok(Math.max(metrics.scroll,metrics.body)<=metrics.width+1,label+" horizontal overflow "+JSON.stringify(metrics));
}
for(const [label,type,options] of cases){
 const browser=await type.launch({headless:true});
 const context=await browser.newContext(options);
 const page=await context.newPage();
 page.setDefaultTimeout(10000);
 const errors=[];
 page.on("pageerror",error=>errors.push(error.message));
 let postAccount=false;
 let runtimeSettings={...settings};
 let chatPolicy={...group,backup_mode:"all",media_mask:31};
 let freshPolicy={id:"6",title:"scope test",peer_kind:"channel",enabled:false,remote_id:null};
 let deferredTask={...task,id:"5",filename:"queued-test.mp4",state:"discovered",queue_state:null};
 let signedIn=false;
 let loginState={state:"idle"};
 let codeTries=0;
 let passwordTries=0;
 let resent=false;
 const qrFixture="data:image/svg+xml,"+encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="320" height="320" viewBox="0 0 320 320"><rect width="320" height="320" fill="white"/><rect x="32" y="32" width="256" height="256" fill="black"/></svg>');
 await page.route("**/api/**",async route=>{
  const req=route.request();
  const name=new URL(req.url()).pathname.slice(5);
  if(name==="auth/login"){
   assert.equal(req.headers().authorization,"Bearer "+token);
   assert.equal(req.headers()["x-tgb-request"],"1");
   signedIn=true;return route.fulfill({status:204});
  }
  assert.equal(req.headers().authorization,undefined);
  if(name==="auth/logout"){signedIn=false;return route.fulfill({status:204});}
  if(!signedIn)return route.fulfill({status:401,body:"unauthorized"});
  if(name==="auth/session")return route.fulfill({status:204});
  if(name==="monitor/events")return route.fulfill({status:200,contentType:"text/event-stream",body:"data: "+JSON.stringify({disk,transfers:[{id:"1",media_id:"3",stage:"download",bytes:1024,total:4096,speed:200}]})+"\n\n"});
  if(name==="accounts/1/login")return route.fulfill({json:loginState});
  if(name.startsWith("accounts/1/")&&req.method()==="POST"){
   const action=name.split("/").pop();
   const body=req.postData()?req.postDataJSON():{};
   if(action==="qr")loginState={state:"waiting",method:"qr",attempt_id:"qr-test",qr:qrFixture};
   else if(action==="phone"){
    assert.equal(body.phone,"+12025550123");
    loginState={state:"code",method:"phone",attempt_id:"phone-test",channel:"app",code_length:5,can_resend:true,resend_at:"2000-01-01T00:00:00Z"};
   }else{
    assert.equal(body.attempt_id,loginState.attempt_id);
    if(action==="cancel")loginState={state:"cancelled",attempt_id:body.attempt_id};
    else if(action==="resend"){resent=true;loginState={...loginState,channel:"sms",can_resend:false};}
    else if(action==="code"){
     codeTries++;
     if(body.code==="00000")loginState={...loginState,error:"invalid_code"};
     else{assert.equal(body.code,"12345");loginState={state:"password",attempt_id:body.attempt_id,method:"phone"};}
    }else if(action==="password"){
     passwordTries++;
     if(body.password==="wrong-test")loginState={...loginState,error:"invalid_password"};
     else{assert.equal(body.password,"correct-test");loginState={state:"authorized",attempt_id:body.attempt_id,method:"phone"};}
    }else return route.fulfill({status:404,body:"not found"});
   }
   return route.fulfill({json:loginState});
  }
  if(name==="accounts"&&req.method()==="POST"){
   const data=req.postDataJSON();
   postAccount=data.name==="Test account"&&data.api_id===123&&data.api_hash.length===32;
   return route.fulfill({json:{id:"1"}});
  }
  if(name==="tasks"||name==="archive"){
   const params=new URL(req.url()).searchParams;
   const source=name==="tasks"?[task,deferredTask,...Array.from({length:123},(_,i)=>({...task,id:String(100+i),filename:"history-"+i+".mp4",state:i===0?"retry_wait":"discovered",queue_state:i===0?"retryable":null,next_retry_at:i===0?new Date(Date.now()+3600000).toISOString():null}))]:fixtures.archive;
   if(!params.has("limit"))return route.fulfill({json:source.slice(0,100)});
   const search=params.get("search")||"",state=params.get("state")||"";
   const filtered=source.filter(r=>(!search||r.filename.toLowerCase().includes(search.toLowerCase()))&&(!state||r.state===state));
   const offset=Number(params.get("offset")),limit=Number(params.get("limit"));
   return route.fulfill({json:{rows:filtered.slice(offset,offset+limit),total:filtered.length}});
  }
  if(name==="tasks/100/retry"&&req.method()==="POST")return route.fulfill({status:409,contentType:"text/plain",body:"retry_window_full\n"});
  if(name==="tasks/5/cancel"&&req.method()==="POST"){deferredTask={...deferredTask,state:"cancelled",can_discard_partial:true};return route.fulfill({json:{ok:true}});}
  if(name==="tasks/5/discard-partial"&&req.method()==="POST"){assert.equal(deferredTask.state,"cancelled");assert.equal(req.postDataJSON().confirm,true);return route.fulfill({json:{ok:true,removed_bytes:4096}});}
  if(name==="tasks/5/retry"&&req.method()==="POST"){deferredTask={...deferredTask,state:"discovered"};return route.fulfill({json:{ok:true}});}
  if(["accounts","chats","storage"].includes(name)&&req.method()==="GET"){
   const params=new URL(req.url()).searchParams;
   const source=name==="chats"?[chatPolicy,freshPolicy,...Array.from({length:123},(_,i)=>({id:String(300+i),title:"older-group-"+i,peer_kind:"chat",enabled:false,remote_id:null}))]:name==="storage"?[remote,...Array.from({length:123},(_,i)=>({id:String(500+i),name:"archive-"+i,kind:"drive",enabled:true}))]:fixtures[name];
   if(!params.has("limit"))return route.fulfill({json:source});
   const offset=Number(params.get("offset")),limit=Number(params.get("limit"));
   const search=(params.get("search")||"").toLowerCase(),state=params.get("state")||"";
   const filtered=source.filter(r=>{
    const label=name!=="chats"?String(r.enabled):!r.remote_id?"未配置":r.desired_state==="stopped"?"已停止":r.desired_state==="paused"?(r.pause_pending?"暂停中":"已暂停"):"已启用";
    return (!search||String(r.title||r.display_name||r.name||"").toLowerCase().includes(search))&&(!state||state===label);
   });
   return route.fulfill({json:{rows:filtered.slice(offset,offset+limit),total:filtered.length}});
  }
  if(name==="chats/6/queue")return route.fulfill({json:{}});
  if(name==="chats/6/policy"&&req.method()==="PUT"){
   const data=req.postDataJSON();assert.equal(data.remote_id,"622");assert.equal(data.backup_mode,"new");assert.equal(data.media_mask,30);assert.equal(data.enabled,true);
   freshPolicy={...freshPolicy,...data};return route.fulfill({json:{ok:true}});
  }
  if(name==="chats/2/stop"&&req.method()==="POST"){
   chatPolicy={...chatPolicy,enabled:false,download_enabled:false,upload_enabled:false,stopped_at:"2026-11-28T00:00:00Z",desired_state:"stopped",pause_pending:false,cancellation_pending:false};
   return route.fulfill({json:{ok:true,cancelled_count:1,cancellation_pending:false}});
  }
  if(name==="chats/2/queue")return route.fulfill({json:{}});
  if(name==="chats/2/backup-state"&&req.method()==="POST"){
   const data=req.postDataJSON();assert.deepEqual(Object.keys(data),["running"]);
   chatPolicy={...chatPolicy,enabled:data.running,download_enabled:data.running,upload_enabled:data.running,stopped_at:data.running?null:chatPolicy.stopped_at,desired_state:data.running?"running":"paused",pause_pending:!data.running};
   return route.fulfill({json:{ok:true}});
  }
  if(name==="chats/2/policy"&&req.method()==="PATCH"){
   const data=req.postDataJSON();assert.deepEqual(Object.keys(data),["scan_interval_seconds"]);
   chatPolicy={...chatPolicy,scan_interval_seconds:data.scan_interval_seconds};return route.fulfill({json:{ok:true}});
  }
  if(name==="settings/admission"&&req.method()==="PUT"){
   const data=req.postDataJSON();assert.deepEqual(data,{download_window:12,chat_download_window:6,history_priority_age_seconds:120});runtimeSettings={...runtimeSettings,...data};return route.fulfill({json:data});
  }
  if(name==="settings")return route.fulfill({json:runtimeSettings});
  if(name in fixtures)return route.fulfill({json:fixtures[name]});
  return route.fulfill({status:404,body:"not found"});
 });
 try{
  await page.goto("http://127.0.0.1:4173/admin/");
  const adminToken=page.getByLabel("管理令牌",{exact:true});
  await adminToken.fill(token);
  assert.equal(await adminToken.getAttribute("type"),"password");
  assert.equal(await adminToken.getAttribute("minlength"),"8");
  await page.getByRole("button",{name:"显示令牌"}).click();
  assert.equal(await adminToken.getAttribute("type"),"text");
  await page.getByRole("button",{name:"隐藏令牌"}).click();
  assert.equal(await adminToken.getAttribute("type"),"password");
  assert.equal(await adminToken.inputValue(),token);
  await page.getByRole("button",{name:"切换主题"}).click();
  await noOverflow(page,label+" alternate login theme");
  await page.getByRole("button",{name:"切换主题"}).click();
  await noOverflow(page,label+" login");
  await page.getByRole("button",{name:"进入控制台"}).click();
  await page.getByText("已归档文件",{exact:true}).waitFor();
  await page.reload();
  await page.getByText("已归档文件",{exact:true}).waitFor();
  await page.getByText("磁盘保护",{exact:true}).waitFor();
  assert.equal(await page.getByText("开发版").count(),0,label+" development badge");
  await page.getByText(version.version,{exact:true}).waitFor();
  await page.getByText(version.commit,{exact:true}).waitFor();
  await noOverflow(page,label+" overview");
  const mobile=await page.evaluate(()=>matchMedia("(max-width:1023px)").matches);
  const nav=page.getByRole("navigation",{name:"主导航"});
  const theme=page.getByRole("button",{name:"切换主题"});
  await theme.click();
  await page.waitForFunction(()=>document.documentElement.classList.contains("dark")===(getComputedStyle(document.documentElement).colorScheme==="dark"));
  await noOverflow(page,label+" theme");
  const pages=[["Telegram 账号","添加与授权 Telegram 账号"],["群组管理","备份策略"],["任务中心","失败任务恢复"],["媒体归档",null],["云存储","添加 Google Drive"],["系统设置","当前运行配置"]];
  for(const [name,heading] of pages){
   if(mobile)await page.getByRole("button",{name:"打开导航"}).click();
   await nav.getByRole("button",{name,exact:true}).click();
   await page.getByRole("heading",{name,exact:true,level:1}).waitFor();
   if(heading)await page.getByRole("heading",{name:heading,exact:true}).waitFor();
   if(name==="系统设置"){
    await page.getByRole("heading",{name:"传输与调度",exact:true}).waitFor();
    await page.getByRole("heading",{name:"磁盘保护",exact:true}).waitFor();
    await page.getByText("10.0 GiB",{exact:true}).waitFor();
    await page.getByLabel("全局下载窗口",{exact:true}).fill("12");
    await page.getByLabel("单群组下载窗口",{exact:true}).fill("13");
    assert.equal(await page.getByRole("button",{name:"保存调度设置",exact:true}).isDisabled(),true);
    await page.getByLabel("单群组下载窗口",{exact:true}).fill("6");
    await page.getByLabel("历史提权等待（秒）",{exact:true}).fill("120");
    await page.getByRole("button",{name:"保存调度设置",exact:true}).click();
    await page.getByText("调度设置已保存，下一轮调度生效",{exact:true}).waitFor();
    await page.getByText("12 个",{exact:true}).waitFor();
    await noOverflow(page,label+" settings");
    continue;
   }
   if(mobile){
    assert.equal(await nav.isVisible(),false,label+" nav did not close");
    await page.getByTestId("mobile-records").waitFor({state:"visible"});
   }else await page.locator("table").waitFor({state:"visible"});
   await noOverflow(page,label+" "+name);
   if(name==="任务中心"){
    await page.getByLabel("选择等待重试任务").selectOption("100");
    await page.getByRole("button",{name:"立即重试",exact:true}).click();
    await page.getByText("下载分派窗口已满（全局、单群组或账号恢复期限制），请稍后重试。",{exact:true}).waitFor();
    await page.getByRole("checkbox",{name:"history-0.mp4 · 等待重试",exact:true}).check();
    await page.getByRole("button",{name:"重试选中项（1）",exact:true}).click();
    await page.getByText("history-0.mp4：下载分派窗口已满（全局、单群组或账号恢复期限制），请稍后重试。",{exact:true}).waitFor();
    await page.getByRole("button",{name:"清除选择",exact:true}).click();
    await page.getByLabel("选择待取消任务").selectOption("5");
    await page.getByRole("button",{name:"取消任务",exact:true}).click();
    await page.getByText("已取消，保留本地与云端文件",{exact:true}).waitFor();
    await page.getByLabel("选择失败任务").selectOption("5");
    page.once("dialog",dialog=>dialog.accept());
    await page.getByRole("button",{name:"清理下载断点",exact:true}).click();
    await page.getByText("已清理下载断点（4,096 字节），任务仍为已取消",{exact:true}).waitFor();
    await page.getByRole("button",{name:"重试",exact:true}).click();
    await page.getByText("已重新入队",{exact:true}).waitFor();
    await page.getByRole("button",{name:"下一页",exact:true}).click();
    await page.getByText("26–50 / 125（全库匹配）",{exact:true}).waitFor();
    await page.getByRole("searchbox",{name:"搜索记录"}).fill("history-122.mp4");
    await page.getByText("1–1 / 1（全库匹配）",{exact:true}).waitFor();
    await page.getByRole("button",{name:"重置筛选",exact:true}).click();
    await page.getByText("1–25 / 125（全库匹配）",{exact:true}).waitFor();
    await noOverflow(page,label+" task cancellation");
   }
   if(name==="群组管理"){
    await page.getByLabel("群组",{exact:true}).selectOption("2");
    await page.getByText("备份状态：已启用",{exact:true}).waitFor();
    await page.getByLabel("补偿扫描间隔（秒）").fill("600");
    await page.getByRole("button",{name:"暂停备份",exact:true}).click();
    await page.getByText("备份状态：暂停中",{exact:true}).waitFor();
    assert.equal(await page.getByRole("button",{name:"暂停备份",exact:true}).count(),0);
    chatPolicy={...chatPolicy,pause_pending:false};
    await page.getByText("备份状态：已暂停",{exact:true}).waitFor({timeout:15000});
    assert.equal(chatPolicy.scan_interval_seconds,300,label+" pause must not save interval");
    await page.getByRole("button",{name:"保存设置",exact:true}).click();
    await page.getByText("设置已保存，备份状态不变",{exact:true}).waitFor();
    assert.equal(chatPolicy.scan_interval_seconds,600);
    assert.equal(chatPolicy.enabled,false);
    await page.getByRole("button",{name:"恢复备份",exact:true}).click();
    await page.getByText("备份状态：已启用",{exact:true}).waitFor();
    assert.equal(chatPolicy.download_enabled,true);
    assert.equal(chatPolicy.upload_enabled,true);
    page.once("dialog",dialog=>dialog.accept());
    await page.getByRole("button",{name:"停止备份",exact:true}).click();
    await page.getByText("备份状态：已停止",{exact:true}).waitFor();
    await page.getByRole("button",{name:"重新启动",exact:true}).click();
    await page.getByText("备份状态：已启用",{exact:true}).waitFor();
    await page.getByLabel("群组",{exact:true}).selectOption("6");
    await page.getByLabel("搜索云存储",{exact:true}).fill("archive-122");
    await page.getByLabel("云存储",{exact:true}).selectOption("622");
    await page.getByLabel("搜索云存储",{exact:true}).fill("");
    assert.equal(await page.getByLabel("云存储",{exact:true}).inputValue(),"622");
    await page.getByLabel("备份范围",{exact:true}).selectOption("new");
    await page.getByRole("checkbox",{name:"图片",exact:true}).uncheck();
    await page.getByRole("button",{name:"保存并启动备份",exact:true}).click();
    await page.getByText("已启用自动备份",{exact:true}).waitFor();
    assert.equal(freshPolicy.backup_mode,"new");
    assert.equal(freshPolicy.media_mask,30);
    await page.getByRole("searchbox",{name:"搜索记录"}).fill("older-group-122");
    await page.getByText("1–1 / 1（全库匹配）",{exact:true}).waitFor();
    await page.getByLabel("群组",{exact:true}).selectOption("422");
    await page.getByRole("button",{name:"保存并启动备份",exact:true}).waitFor();
    await page.getByRole("button",{name:"重置筛选",exact:true}).click();
    await page.getByText("1–25 / 125（全库匹配）",{exact:true}).waitFor();
    await noOverflow(page,label+" backup controls");
   }
   if(name==="Telegram 账号"){
    await page.getByLabel("账号备注").fill("Test account");
    await page.getByLabel("API ID",{exact:true}).fill("123");
    await page.getByLabel("API Hash").fill("a".repeat(32));
    await page.getByRole("button",{name:"创建账号",exact:true}).click();
    await page.getByText("账号已创建，请选择授权方式。",{exact:true}).waitFor();
    assert.ok(postAccount,label+" account form payload");
    await noOverflow(page,label+" account feedback");
    await page.getByRole("button",{name:"扫码授权",exact:true}).click();
    await page.getByText("授权状态：等待扫码",{exact:true}).waitFor();
    const image=page.getByRole("img",{name:"Telegram 登录二维码"});
    await image.waitFor({state:"visible"});
    await page.waitForFunction(()=>{const img=document.querySelector(".login-qr");return img?.complete&&img.naturalWidth>0;});
    const rect=await image.boundingBox();
    assert.ok(rect&&rect.width>=180&&rect.width<=257&&Math.abs(rect.width-rect.height)<=1,label+" incorrect QR layout "+JSON.stringify(rect));
    await noOverflow(page,label+" QR");
    await page.getByRole("button",{name:"取消授权",exact:true}).click();
    await page.getByText("授权状态：已取消",{exact:true}).waitFor();
    await page.getByRole("button",{name:"手机号登录",exact:true}).click();
    await page.getByLabel("手机号（含国际区号）").fill("+12025550123");
    await page.getByRole("button",{name:"发送验证码",exact:true}).click();
    await page.getByText("授权状态：等待验证码",{exact:true}).waitFor();
    await page.getByText("请查看已登录 Telegram 客户端内的官方登录通知。",{exact:true}).waitFor();
    await noOverflow(page,label+" phone");
    await page.getByRole("button",{name:"重新发送验证码",exact:true}).click();
    await page.getByText("请查看手机短信。",{exact:true}).waitFor();
    await page.getByLabel("Telegram 验证码",{exact:true}).fill("00000");
    await page.getByRole("button",{name:"验证验证码",exact:true}).click();
    await page.getByText("验证码错误，请重新输入。",{exact:true}).waitFor();
    await page.getByLabel("Telegram 验证码",{exact:true}).fill("12345");
    await page.getByRole("button",{name:"验证验证码",exact:true}).click();
    await page.getByText("授权状态：等待二次验证",{exact:true}).waitFor();
    await page.getByLabel("二次验证密码").fill("wrong-test");
    await page.getByRole("button",{name:"验证",exact:true}).click();
    await page.getByText("二次验证密码错误，请重试。",{exact:true}).waitFor();
    await page.getByLabel("二次验证密码").fill("correct-test");
    await page.getByRole("button",{name:"验证",exact:true}).click();
    await page.getByText("授权状态：已授权",{exact:true}).waitFor();
    assert.ok(resent&&codeTries===2&&passwordTries===2,label+" phone flow");
    await noOverflow(page,label+" authorized");
   }
  }
  await page.getByRole("button",{name:"退出",exact:true}).click();
  await page.getByRole("button",{name:"进入控制台"}).waitFor();
  await page.reload();
  await page.getByRole("button",{name:"进入控制台"}).waitFor();
  assert.deepEqual(errors,[],label+" page errors");
  console.log("PASS "+label);
 }finally{await context.close();await browser.close()}
}
