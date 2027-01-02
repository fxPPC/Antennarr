// Exercise the embedded UI with deterministic operator and guide responses.
import assert from 'node:assert/strict';
import {mkdir, readFile} from 'node:fs/promises';
import {execFileSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';
import {join} from 'node:path';
import {createRequire} from 'node:module';
const require = createRequire(import.meta.url);
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server = process.argv[2] === '--server' ? process.argv[3] : '';
// Keep automated navigation within the real server's admin request budget.
// The mocked views need no pacing. Real 429 responses still fail the test.
const browser = await chromium.launch({executablePath:process.env.CHROMIUM_PATH || undefined, headless:true, slowMo:server ? 30 : 0});
const viewportSizes = [{width:1280,height:900},{width:375,height:812},{width:2280,height:1000}];
const imageDir = process.env.ANTENNARR_UI_SCREENSHOTS === '1'
  ? fileURLToPath(new URL('../.artifacts/alpha12-screenshots/', import.meta.url))
  : null;

async function assertNavigationContrast(page) {
  const links = await page.locator('.masthead nav a, .page-tabs a').evaluateAll(nodes => {
    function values(colour) { return colour.match(/[\d.]+/g).map(Number); }
    function luminance(rgb) {
      return rgb.slice(0,3).map(c => c / 255).map(c => c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4)
        .reduce((sum, value, i) => sum + value * [.2126,.7152,.0722][i], 0);
    }
    return nodes.filter(node => node.getClientRects().length).map(node => {
      const ink = luminance(values(getComputedStyle(node).color));
      let surface = node;
      let background;
      while (surface) {
        const rgb = values(getComputedStyle(surface).backgroundColor);
        if (rgb.length === 3 || rgb[3] === 1) { background = luminance(rgb); break; }
        surface = surface.parentElement;
      }
      return [node.textContent, (Math.max(ink, background) + .05) / (Math.min(ink, background) + .05)];
    });
  });
  assert.ok(links.length >= 5);
  for (const [label, ratio] of links) assert.ok(ratio >= 4.5, label + ' contrast is ' + ratio.toFixed(2));
}

async function assertPageLayout(page, section) {
  const bounds = await page.locator(section).evaluate(node => {
    const box = selector => node.querySelector(selector).getBoundingClientRect().toJSON();
    return {header:box('.page-heading'), tabs:box('.page-tabs'), actions:box('.page-actions')};
  });
  assert.ok(bounds.tabs.top >= bounds.header.bottom, 'Subsections follow the heading');
  assert.ok(bounds.actions.top >= bounds.tabs.bottom, 'Page actions follow the subsections');
  assert.equal(bounds.actions.left, bounds.header.left, 'Page actions are left aligned');
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
}

async function run(viewport) {
  const page = await browser.newPage({viewport});
  const errors = [];
  page.on('pageerror',e=>errors.push(e.message));
  page.setDefaultTimeout(6000);
  const profile = {id:'primary',name:'London',market:'London',country:'GB',guide_location:'SW1A 1AA',enabled:true,
    preset_id:'uk-london',channel_count:2,tuner_url:'http://tv.test:39193'};
  const programmes = {now:{title:'Local news',start:1700000000,stop:1700003600},next:{title:'Sports desk',start:1700003600,stop:1700007200}};
  const candidate = {id:'station-a',station:'BBC One London',name:'BBC One London',source:'provider.example',...programmes};
  const channels = ['BBC One','BBC Two'].map((name,i)=>({name,number:String(i+1),profile_id:'primary',id:'channel-'+i,enabled:true,aliases:[],region:'GB'}));
  const roster = {channels:channels.map((ch,i)=>({channel_id:ch.id,count:i?1:3,providers:2,policy:{target:4}}))};
  const transfers = {since:1700000000, total_body_bytes:1500, transport_decoded_bytes:100, body_bytes:{guide:100, catalogue_access:200, media_probe:300, live_candidate:100, live_primary:500, live_standby:300, other:0}};
  let monitorReads = 0;
  const monitor = {upstream_transfers:transfers,playback:{viewers:0,outgoing_streams:[]},live:[],work:{},checker:{},database:{channels:{},coverage:{},queue:{},progress:{}}};
  const summary = {state:'conflict',origins:2,until:1700007200,first_gap:1700007200,coverage_seconds:7200,busy_source:true,...programmes};
  let pin = '',externalURL = '',receivedImport = null, v13 = false;
  let importID = 6, manualJob = {state:'idle'};
  let rules = {account_failures:2, account_capacity:5, stream_failures:2};
  const second = {...profile,id:'second',name:'New York'};
  const off = {...profile,id:'off',name:'Sports',enabled:false};
  const savedAccount = {id:12,provider:'fixture.example',kind:'xtream',state:'suspect',status:'full',capacity_strikes:3,consecutive_failures:0};
  let setup = {state:'pending',step:'tuner',profile_id:'',has_sources:false};
  let installed = false;
  const settings = {xmltv_disabled:false}, settingsWrites = [];
  const initialFeedSettings = {enabled:false,authorised:false,subreddit:'',refill_threshold:5000,pacing_seconds:63,max_age_days:10};
  const autofeed = {
    settings:{...initialFeedSettings},
    key_set:false,
    status:{message:'Autofeed is disabled.',queue_count:null,result:null,log:[]}
  };
  const mutate = (path,body)=>{
    switch(path) {
      case 'guide/pin': assert.equal(body.channel_id,channels[0].id); pin=body.candidate_id; return {};
      case 'guide/feed': externalURL=body.url; return {};
      case 'guide/refresh': return {};
      case 'import':
        receivedImport=body;
        manualJob={job_id:++importID,state:'running',origin:'manual'};
        return manualJob;
      case 'setup': setup={...setup,...body}; return setup;
      case 'profiles':
        assert.deepEqual(body,{preset_id:profile.preset_id});
        assert.equal(settings.xmltv_disabled,true,'Save No before a new tuner can download listings');
        installed = true;
        return profile;
      case 'settings':
        settingsWrites.push(body);
        Object.assign(settings,body);
        profile.xmltv_disabled = settings.xmltv_disabled;
        return {settings};
      case 'autofeed': {
        const {api_key,clear_api_key,...settings} = body;
        if (clear_api_key) {
          assert.equal(api_key, '');
          assert.equal(settings.enabled, false);
          autofeed.key_set = false;
        } else if (api_key) {
          assert.equal(api_key, 'fixture-only');
          autofeed.key_set = true;
        }
        autofeed.settings = settings;
        autofeed.status.message = settings.enabled ? 'Checking Redlisten.' : 'Autofeed is disabled.';
        return autofeed;
      }
      case 'removal-policy/preview': return {account_capacity:4};
      case 'input/portal/refresh': assert.equal(body.account_id,13); return {channels:42};
      case 'removal-policy': rules={...rules,...body}; return rules;
      default: throw Error('Unexpected POST /api/' + path);
    }
  };
  const read = (path,query)=>{
    if (path === 'input/import/' + manualJob.job_id) return manualJob;
    switch(path) {
      case 'guide': return {feed_configured:!!externalURL,feed_host:externalURL?'epg.example':'',channels:{
        [channels[0].id]:{...summary,state:pin?'pinned':'conflict',pin},[channels[1].id]:{state:'gap',coverage_seconds:0,first_gap:1700000000,next:programmes.next}}};
      case 'guide/channel': return {candidates:[candidate],...summary,pin};
      case 'guide/stations': return {candidates:[candidate]};
      case 'profiles': return !installed ? [] : v13 ? [profile,second,off] : [profile];
      case 'autofeed': return autofeed;
      case 'presets': return [{id:profile.preset_id,name:profile.name,channels:profile.channel_count}];
      case 'events': case 'roster/channel-0': case 'roster/channel-1': return [];
      case 'listeners': return {port_range:'39192-39198',tuner_ports:[39193,39194],available_slots:1};
      case 'channels': return !installed ? [] : v13 ? [
        ...Array.from({length:32}, (_,i)=>({...channels[0],id:'channel-'+i,number:String(i+1),catalogue_hosts:i===0?1:3,name:'London '+(i+1)})),
        {...channels[0],id:'new-york',profile_id:second.id,name:'New York One'}
      ] : channels;
      case 'monitor': monitorReads++; return monitor;
      case 'roster': return v13 && query.get('profile_id') === second.id
        ? {channels:[{channel_id:'new-york',count:7,policy:{target:10}}]} : roster;
      case 'setup': return setup;
      case 'input/import': return query.get('origin') === 'manual'
        ? manualJob : {job_id:31,state:'running',origin:'autofeed'};
      case 'settings': return settings;
      case 'login': return {username:'admin'};
      case 'removal-policy': return rules;
      case 'input/accounts': return v13 ? {items:[savedAccount], offset:Number(query.get('offset')),limit:50,total:2486,has_next:true}
        : {items:[],offset:0,limit:50,total:0,has_next:false};
      case 'input/accounts/12': return {account:savedAccount,checks:[{kind:'account_capacity_strike',reason:'Account was full',happened:1700000000}],streams:{items:[{id:5,name:'Fixture channel',state:'ready',consecutive_failures:1}],total:1,offset:0,limit:50,has_next:false}};
      case 'input/accounts/13': case 'input/accounts/14': {
        const id = Number(path.split('/').at(-1));
        return {account:{id,provider:'fixtures.example',kind:'portal',status:id === 13 ? 'ready' : 'needs_playlist',
          state:id === 13 ? 'healthy' : 'needs_playlist'},checks:[],streams:{items:[],total:0,offset:0,limit:50,has_next:false}};
      }
      case 'input/import/history': return {items:[],offset:0,limit:50,total:0,has_next:false};
      case 'input/import/31': return {job_id:31,state:'imported',origin:'autofeed',accounts_added:8};
      case 'timeline': return {items:[{id:3,kind:'failover',group:'playback',channel:'New York One',tuner:'New York',channel_id:'new-york',profile_id:'second',reason:'The primary feed stopped. Playback continued on the backup.',account_id:12,previous_account_id:9,happened:1700000000}],offset:0,limit:50,has_next:false};
      default: throw Error('Unexpected GET /api/' + path);
    }
  };
  await page.route('**/*',async route=>{
    try {
      const url=new URL(route.request().url()), path=url.pathname;
      if(path.startsWith('/api/')) {
        const key=path.slice(5);
        const data=route.request().method()==='POST'?mutate(key,route.request().postDataJSON()):read(key,url.searchParams);
        return await route.fulfill({json:data});
      }
      const file = path === '/' ? 'index.html' : path.replace(/^\/admin\//,'');
      if(!/^(?:ui\/)?[\w.-]+$/.test(file)) throw Error('Invalid fixture asset');
      const ext=file.split('.').at(-1);
      const body=await readFile(new URL('../internal/admin/'+file,import.meta.url));
      await route.fulfill({body,contentType:{html:'text/html',css:'text/css',js:'text/javascript',png:'image/png'}[ext]});
    } catch(e) { errors.push(e.message); await route.fulfill({status:500,body:e.message}); }
  });
  await page.goto('http://antennarr.test/#status');
  const wizard = page.locator('#setup-guide');
  const city = wizard.locator('#setup-tuner');
  const choices = wizard.locator('#setup-xmltv');
  const yes = choices.getByRole('radio',{name:/^Yes/});
  const no = choices.getByRole('radio',{name:/^No/});
  const next = wizard.getByRole('button',{name:'Next',exact:true});
  await choices.waitFor();
  assert.match(await choices.innerText(), /Plex’s own guide/);
  assert.match(await choices.innerText(), /Jellyfin/);
  assert.match(await choices.innerText(), /downloads can use a lot of data/);
  assert.equal(await choices.locator('input:checked').count(),0);
  await no.check();
  assert.equal(await next.isDisabled(),true,'Choosing No still requires a tuner');
  await city.selectOption('preset:uk-london');
  assert.equal(await next.isEnabled(),true);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  if (imageDir) await wizard.screenshot({path:join(imageDir,'setup-xmltv-'+viewport.width+'.png')});
  await wizard.getByRole('button',{name:'Skip for now'}).click();
  await page.getByText('Setup saved. Reopen it from Settings → Login & backups.',{exact:true}).waitFor();
  assert.deepEqual(settingsWrites,[]);
  assert.equal(installed,false);

  // Open Settings before saving so a stale cached checkbox would fail the test.
  const checkGuides = async enabled => {
    await page.getByRole('link',{name:'Settings',exact:true}).click();
    await page.getByRole('link',{name:'Guides',exact:true}).click();
    const maintain = page.getByRole('checkbox',{name:'Maintain XMLTV guides'});
    await maintain.waitFor();
    assert.equal(await maintain.isChecked(),enabled);
  };
  await checkGuides(true);
  await page.getByRole('link',{name:'Login & backups'}).click();
  await page.getByRole('button',{name:'Open setup wizard'}).click();
  await city.selectOption('preset:uk-london');
  await no.check();
  await page.route('**/api/settings',route=>route.request().method()==='POST'
    ? route.fulfill({status:503,body:'Settings save failed'}) : route.fallback());
  await next.click();
  await wizard.getByText('Settings save failed',{exact:true}).waitFor();
  await page.unroute('**/api/settings');
  await page.evaluate(()=>import('/admin/ui/setup.js').then(m=>m.poll()));
  assert.equal(await no.isChecked(),true,'A poll must preserve the selection after a failed save');
  assert.equal(await next.isEnabled(),true);
  assert.equal(installed,false);
  assert.equal(setup.step,'tuner');
  await next.click();
  await wizard.locator('#setup-sources').waitFor();
  assert.deepEqual(settingsWrites,[{xmltv_disabled:true}]);
  await checkGuides(false);
  await page.getByRole('link',{name:'Overview',exact:true}).click();
  await wizard.getByRole('button',{name:'Back',exact:true}).click();
  await choices.waitFor();
  assert.equal(await no.isChecked(),true);
  assert.equal(await city.inputValue(),'profile:primary');
  await yes.check();
  await next.click();
  await wizard.locator('#setup-sources').waitFor();
  assert.deepEqual(settingsWrites,[{xmltv_disabled:true},{xmltv_disabled:false}]);
  await checkGuides(true);
  setup = {...setup,step:'plex',has_sources:true};
  await page.getByRole('link',{name:'Overview',exact:true}).click();
  await wizard.getByRole('button',{name:'Connect to Jellyfin'}).click();
  assert.equal(await wizard.getByRole('textbox',{name:'XMLTV guide URL'}).inputValue(),'http://tv.test:39193/guide.xml');
  await wizard.getByRole('button',{name:'Connect to Plex'}).click();
  assert.equal(await wizard.getByRole('textbox',{name:'Tuner address',exact:true}).inputValue(),profile.tuner_url);
  const finish = wizard.getByRole('button',{name:'Finish setup'});
  const completion = page.getByRole('dialog',{name:'Setup complete'});
  const failSave = route => route.request().method() === 'POST'
    ? route.fulfill({status:503,body:'Could not save setup progress'}) : route.fallback();
  await page.route('**/api/setup',failSave);
  await finish.click();
  await wizard.getByText('Could not save setup progress',{exact:true}).waitFor();
  assert.equal(await completion.isVisible(),false);
  await page.unroute('**/api/setup',failSave);
  await finish.click();
  await completion.getByText(/more than 24 hours/).waitFor();
  await completion.getByText(/more reliable playback, add more accounts to the input queue on the Sources page/).waitFor();
  assert.equal(setup.state,'complete');
  const dismiss = completion.getByRole('button',{name:'Got it'});
  assert.equal(await dismiss.evaluate(e=>document.activeElement===e),true);
  if (imageDir) await completion.screenshot({path:join(imageDir,'setup-complete-'+viewport.width+'.png')});
  await completion.getByRole('link',{name:'Open Sources'}).click();
  await page.locator('#open-import').click();
  await page.locator('#source-import textarea').waitFor();
  await page.locator('#import-dialog').getByRole('button',{name:'Close'}).click();
  assert.equal(new URL(page.url()).hash,'#input');
  assert.equal(await completion.isVisible(),false);
  await Promise.all([page.waitForResponse('**/api/setup'),page.getByRole('link',{name:'Overview',exact:true}).click()]);
  await Promise.all([page.waitForResponse('**/api/setup'),page.reload()]);
  assert.equal(await completion.isVisible(),false);
  assert.equal(await wizard.isVisible(),false);
  await page.getByRole('link',{name:'Tuners',exact:true}).click();
  await page.locator('#tuner-directory a').filter({hasText:'London'}).click();
  const output=page.locator('#output');
  await output.getByRole('button',{name:'Connect to Jellyfin'}).click();
  assert.equal(await output.getByRole('textbox',{name:'M3U playlist URL'}).inputValue(),profile.tuner_url+'/playlist.m3u');
  const health=output.getByRole('combobox',{name:'Show channels'});
  await health.selectOption('missing');
  assert.deepEqual(await output.locator('.tuner-channels > details:visible strong').allTextContents(),['BBC Two']);
  const gap = output.locator('[data-channel-id="channel-1"]');
  await gap.getByText('No listing now',{exact:true}).waitFor();
  await gap.getByText('Gap in guide · 0 h continuous · first gap now',{exact:true}).waitFor();
  await gap.getByText(/Sports desk/).first().waitFor();
  await health.selectOption('conflict');
  const row = output.locator('[data-channel-id="channel-0"]');
  await row.getByText(/2 h continuous · first gap .*Refill deferred: source busy/).waitFor();
  await row.locator(':scope > summary').focus();
  await page.keyboard.press('Enter');
  await row.getByText('Compare guide sources',{exact:true}).click();
  await row.getByRole('button',{name:/^Pin BBC One London/}).click();
  await health.selectOption('');
  await row.getByText('Guide station pinned.',{exact:true}).waitFor();
  await row.getByRole('searchbox').fill('BBC');
  await row.getByRole('button',{name:'Find station',exact:true}).click();
  const foundPin = row.locator('.guide-candidates').last().getByRole('button',{name:'Pinned BBC One London from provider.example'});
  await foundPin.waitFor();
  assert.equal(await foundPin.isDisabled(),true);
  await row.getByRole('button',{name:'Use automatic selection'}).click();
  await row.getByText('Automatic selection restored.').waitFor();
  const term=row.getByRole('searchbox',{name:'Find another guide station'});
  await term.fill('local');
  await term.focus();
  await page.evaluate(()=>import('/admin/ui/output.js').then(m=>m.refresh()));
  assert.equal(await term.inputValue(),'local');
  assert.equal(await term.evaluate(e=>document.activeElement===e),true);
  await row.getByRole('button',{name:'Find station',exact:true}).click();
  await row.locator('.guide-candidates').last().getByText('BBC One London',{exact:true}).waitFor();
  const channelFilter = output.getByRole('searchbox',{name:'Find a channel'});
  const visibleChannels = output.locator('.tuner-channels > details:visible > summary .channel-identity strong');
  await channelFilter.fill('BBC Two');
  await health.selectOption('missing');
  assert.deepEqual(await visibleChannels.allTextContents(),['BBC Two']);

  const currentTab = tab => output.locator(`[data-tuner-tab="${tab}"][aria-current="page"]`);
  await output.getByRole('link',{name:'Guide',exact:true}).click();
  await currentTab('guide').waitFor();
  assert.equal(await channelFilter.inputValue(),'');
  assert.equal(await health.inputValue(),'');
  assert.deepEqual(await visibleChannels.allTextContents(),['BBC One','BBC Two']);

  await page.goBack();
  await currentTab('lineup').waitFor();
  assert.equal(await channelFilter.inputValue(),'BBC Two');
  assert.equal(await health.inputValue(),'missing');
  assert.deepEqual(await visibleChannels.allTextContents(),['BBC Two']);

  await page.goForward();
  await currentTab('guide').waitFor();
  assert.equal(await channelFilter.inputValue(),'');
  assert.equal(await health.inputValue(),'');
  assert.deepEqual(await visibleChannels.allTextContents(),['BBC One','BBC Two']);
  await assertPageLayout(page,'#output');
  await output.getByLabel('External XMLTV URL').fill('https://epg.example/listings.xml');
  await output.getByRole('button',{name:'Save feed'}).click();
  await output.getByText('External feed · epg.example').waitFor();
  await output.getByRole('button',{name:'Remove feed'}).click();
  await output.getByText('External guide removed.').waitFor();
  await testChannelLogos(page, channels[0], row);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.getByRole('link',{name:'Sources',exact:true}).click();
  assert.equal(await page.locator('#portal-form').count(),0);
  await page.locator('#open-import').click();
  const form=page.locator('#import-form');
  const encodedList=Buffer.from('https://operator.example/subscriptions.txt').toString('base64');
  await form.locator('textarea').fill(encodedList);
  await form.getByRole('checkbox').check();
  await form.getByRole('button',{name:'Import list'}).click();
  await form.getByText('Reading your list in the background…').waitFor();
  assert.deepEqual(receivedImport,{text:encodedList,authorised:true});
  await page.locator('#import-dialog').getByRole('button',{name:'Close'}).click();
  await page.getByRole('link',{name:'Autofeed settings'}).click();
  await page.locator('#autofeed-key-status').getByText('No key saved.').waitFor();
  await switchTuners(page,profile,channels,roster);
  manualJob = {...manualJob,state:'imported',processed:1};
  setup = {state:'active',step:'sources',profile_id:'primary',has_sources:false};
  await page.getByRole('link',{name:'Overview',exact:true}).click();
  await next.waitFor();
  await page.getByRole('link',{name:'Tuners',exact:true}).click();
  await wizard.waitFor({state:'hidden'});
  await page.route('**/api/setup',r=>r.fulfill({status:503,body:'Setup temporarily unavailable'}),{times:1});
  await page.getByRole('link',{name:'Overview',exact:true}).click();
  await page.getByText('Setup temporarily unavailable',{exact:true}).waitFor();
  // Let the normal five-second dashboard poll restore the wizard.
  await next.waitFor({timeout:12000});
  assert.equal(await page.locator('#setup-outcome').textContent(),'');
  assert.equal(await next.isDisabled(),true);
  assert.equal(await wizard.locator('#import-form').isVisible(),false);

  const useAutofeed = wizard.getByRole('radio',{name:'Use Autofeed',exact:true});
  const useManual = wizard.getByRole('radio',{name:/Enter URLs manually/i});
  if (viewport.width === viewportSizes[1].width) {
    // A failed Autofeed read must not block the independent manual option.
    const failedFeedRead = page.waitForResponse(r => r.url().endsWith('/api/autofeed') && r.status() === 503,{timeout:12000});
    await page.route('**/api/autofeed',r=>r.fulfill({status:503,body:'Autofeed temporarily unavailable'}),{times:1});
    await useManual.check();
    const manual = wizard.locator('#import-form');
    await manual.waitFor();
    await manual.locator('textarea').fill('https://manual.example/list.txt');
    await manual.getByRole('checkbox').check();
    await manual.getByRole('button',{name:'Import list'}).click();
    await manual.getByText('Reading your list in the background…').waitFor();
    assert.deepEqual(receivedImport,{text:'https://manual.example/list.txt',authorised:true});
    await failedFeedRead;
    assert.equal(autofeed.settings.enabled,false);
    assert.equal(await next.isDisabled(),true);
    manualJob = {...manualJob,state:'failed',summary:'No entries found in the fixture list.'};
    await manual.getByText('No entries found in the fixture list.').waitFor({timeout:12000});
    assert.equal(await manual.locator('textarea').inputValue(),'https://manual.example/list.txt');
    assert.equal(await next.isDisabled(),true);
    await manual.getByRole('button',{name:'Import list'}).click();
    await manual.getByText('Reading your list in the background…').waitFor();
    manualJob = {...manualJob,state:'imported',processed:1};
  } else {
    await useAutofeed.check();
    const feedForm = wizard.locator('#setup-autofeed-form');
    const key = feedForm.getByLabel('Redlisten API key',{exact:true});
    const subreddit = feedForm.getByLabel('Subreddit',{exact:true});
    const enable = feedForm.getByRole('button',{name:'Enable Autofeed'});
    const permission = feedForm.getByRole('checkbox',{name:/I am authorised/});
    await key.waitFor();
    if (imageDir) await wizard.screenshot({path:join(imageDir,'setup-autofeed-'+viewport.width+'.png')});
    await subreddit.fill('fixture');
    await key.fill('fixture-only');
    await useManual.check();
    await wizard.locator('#import-form').waitFor();
    await useAutofeed.check();
    assert.equal(await key.inputValue(),'');
    assert.equal(await subreddit.inputValue(),'fixture');
    await key.fill('fixture-only');
    await enable.click();
    assert.equal(autofeed.settings.enabled,false,'authorisation is required');
    await permission.check();
    const unavailable = r => r.request().method() === 'POST'
      ? r.fulfill({status:503,body:'Could not save Autofeed settings'}) : r.fallback();
    await page.route('**/api/autofeed',unavailable);
    await enable.click();
    await wizard.getByText('Could not save Autofeed settings',{exact:true}).waitFor();
    assert.equal(await key.inputValue(),'fixture-only');
    await page.unroute('**/api/autofeed',unavailable);
    await enable.click();
    await feedForm.getByText(/Key saved/).waitFor();
    assert.deepEqual(autofeed.settings,{...initialFeedSettings,subreddit:'fixture',authorised:true,enabled:true});
    assert.equal(await key.inputValue(),'');
    assert.equal(await next.isDisabled(),true);
    await page.getByRole('link',{name:'Sources',exact:true}).click();
    await page.getByRole('link',{name:'Autofeed settings'}).click();
    await page.locator('#autofeed-key-status').getByText(/Key saved/).waitFor();
    assert.equal(await page.locator('#autofeed-form input[name=subreddit]').inputValue(), 'fixture');
    await page.getByRole('link',{name:'Overview',exact:true}).click();
    await page.reload();
    await wizard.getByText('Checking Redlisten.',{exact:true}).waitFor();
    assert.equal(await useAutofeed.isChecked(),true);
    assert.equal(await key.inputValue(),'');
    assert.equal(await next.isDisabled(),true);
  }
  setup = {...setup,has_sources:true};
  await wizard.getByText(/Accounts are saved/).waitFor({timeout:12000});
  await next.focus();
  await page.keyboard.press('Enter');
  await wizard.getByRole('heading',{name:'Connect your media server'}).waitFor();
  const connect = wizard.getByRole('button',{name:'Connect to Jellyfin'});
  await connect.focus();
  await page.keyboard.press('Space');
  assert.equal(await wizard.getByRole('textbox',{name:'XMLTV guide URL'}).inputValue(),profile.tuner_url+'/guide.xml');
  await finish.click();
  await completion.waitFor();
  if (viewport.width === viewportSizes[0].width) await page.keyboard.press('Escape');
  else await dismiss.click();
  await completion.waitFor({state:'hidden'});
  assert.equal(await page.locator('#status-heading').evaluate(e=>document.activeElement===e),true);
  await page.getByRole('link',{name:'Sources',exact:true}).click();
  const upstream = page.locator('#upstream-info');
  await upstream.locator('summary').click();
  await upstream.getByText(/1.5 kB read from provider responses/).waitFor();
  assert.equal(await upstream.locator('dt').count(),7);
  assert.equal(await upstream.getByText('Live primaries',{exact:true}).locator('+ dd').textContent(),'500 B');
  const bandwidth = upstream.locator('#guide-bandwidth');
  assert.equal(await bandwidth.isVisible(),false, 'Older monitor responses omit guide usage');
  const refreshSources = () => page.evaluate(async () => {
    const input = await import('/admin/ui/input.js');
    await input.route();
    await input.refresh();
  });
  transfers.body_bytes.guide = 360000000;
  transfers.total_body_bytes = 360001400;
  monitor.guide_bandwidth = {
    used_bytes:360000000, remaining_bytes:140000000, limit_bytes:500000000, station_reserve_bytes:20000000,
    top_feeds:[
      {feed_id:'1234567890abcdef12345678',kind:'bulk',received_bytes:358500000},
      {feed_id:'eb99b75480ab983015ee7bf4',kind:'station',received_bytes:1500000}
    ]
  };
  await refreshSources();
  await bandwidth.getByText('360 MB of 500 MB used').waitFor();
  assert.equal(await bandwidth.locator('#guide-remaining').textContent(),'140 MB left');
  assert.deepEqual(await bandwidth.getByRole('meter').evaluate(m => [m.value,m.max]),[360000000,500000000]);
  assert.deepEqual(await bandwidth.locator('code').allTextContents(),monitor.guide_bandwidth.top_feeds.map(feed => feed.feed_id));
  assert.match(await bandwidth.locator('tbody tr').first().textContent(),/Bulk XMLTV.*358.5 MB/);
  assert.match(await bandwidth.locator('tbody tr').last().textContent(),/Station lookup.*1.5 MB/);
  assert.equal(await bandwidth.locator('.table-wrap').evaluate(n => n.scrollWidth <= n.clientWidth),true);
  if (imageDir) await upstream.screenshot({path:join(imageDir,'guide-bandwidth-'+viewport.width+'.png')});

  // Historical usage remains in the monitor even when XMLTV is switched off.
  const guideRow = upstream.getByText('Programme guides',{exact:true});
  const maintain = page.getByRole('checkbox',{name:'Maintain XMLTV guides'});
  await checkGuides(true);
  await maintain.uncheck();
  await page.getByText('XMLTV guides are off for all tuners.').waitFor();
  await page.getByRole('link',{name:'Sources',exact:true}).click();
  await upstream.getByText(/360 MB read from provider responses/).waitFor();
  await bandwidth.waitFor({state:'hidden'});
  assert.equal(await guideRow.count(),0);
  assert.equal(await upstream.locator('dt').count(),6);
  assert.equal(await upstream.getByText('Live primaries',{exact:true}).locator('+ dd').textContent(),'500 B');
  await checkGuides(false);
  await maintain.check();
  await page.getByText('XMLTV follows each tuner’s guide setting.').waitFor();
  await page.getByRole('link',{name:'Sources',exact:true}).click();
  await bandwidth.getByText('360 MB of 500 MB used').waitFor();
  assert.equal(await guideRow.locator('+ dd').textContent(),'360 MB');

  // A disabled tuner cannot keep the meter visible. One active tuner can.
  v13 = true;
  profile.guides_disabled = second.guides_disabled = true;
  transfers.body_bytes.guide = 0;
  transfers.total_body_bytes = 1400;
  Object.assign(monitor.guide_bandwidth,{used_bytes:0, remaining_bytes:500000000, top_feeds:[]});
  await refreshSources();
  await upstream.getByText(/1.4 kB read from provider responses/).waitFor();
  assert.equal(await bandwidth.isVisible(),false);
  assert.equal(await guideRow.count(),0);
  if (imageDir) await upstream.screenshot({path:join(imageDir,'guides-off-'+viewport.width+'.png')});
  second.guides_disabled = false;
  await refreshSources();
  await bandwidth.getByText('No guide downloads in the last hour.').waitFor();
  assert.equal(await guideRow.locator('+ dd').textContent(),'0 B');
  profile.guides_disabled = false;
  v13 = false;
  assert.equal(await bandwidth.locator('table').count(),0);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.getByRole('link',{name:'Overview',exact:true}).click();
  await page.locator('#channel-coverage').getByText('Partial roster').waitFor();
  v13 = true;
  monitor.playback.outgoing_streams = [{channel_id:'channel-0',viewers:1,thumbnail_revision:2},{channel_id:'new-york',viewers:1,thumbnail_revision:3}];
  monitor.playback.viewers = 2;
  monitor.playback.outgoing_streams[0].connections = [{viewer_id:19,last_flush_age_ms:90,max_flush_gap_ms:1100,queued_bytes:0}];
  monitor.recent_viewers = [{kind:'ended',at:'2026-12-15T10:12:11Z',viewer_id:18,channel_id:'channel-0',reason:'request_cancelled',last_flush_age_ms:108,max_flush_gap_ms:620}];
  monitor.playback_totals = {since:1699990000,starts:8,failovers:2,source_failures:5,primary_failures:2,standby_failures:1,candidate_failures:2};
  Object.assign(monitor.database,{collected:1700000000,coverage:{total:33,verified:11,target:138,
      oldest_verification_age_seconds:97200,newest_verification_age_seconds:20,overdue:1,overdue_after_seconds:86400,unknown_verification:0},eligible_discovery:12,
    queue:{access:0,discovery:12,available:0,resting:0,capacity_wait:0},
    progress:{last_check:1699999980,last_success:1699999980,last_discovery:1699999900,last_access:1699999890}});
  monitor.live = [{channel_id:'channel-0',primary:12,ghost:9,standby:'receiving'},{channel_id:'new-york',primary:12}];
  monitor.work.active = [{message:'Finding a backup for New York One'}];
  await page.route('**/api/outgoing/*/thumbnail?*',r=>r.fulfill({status:204}));
  await page.reload();
  const Overview = page.locator('#live-overview');
  await Overview.getByText('2 accounts in use',{exact:false}).waitFor().catch(async error => {
    throw new Error([error.message, await page.locator('#notice').textContent(), await Overview.textContent(), ...errors].join('\n'));
  });
  assert.equal(await page.locator('#overview-diagnostics, #live-streams, #status-hero, #status-collected').count(),0);
  assert.equal(await page.getByText('Playback and background diagnostics',{exact:true}).count(),0);
  assert.equal(await page.locator('#overview-accounts tbody tr').count(),3);
  await Overview.locator('#overview-accounts').getByText('Since restart · 8 channel starts · 2 source switches · 5 source failures (2 primary)').waitFor();
  await Overview.getByText('Delivery details',{exact:true}).click();
  await Overview.getByText(/Viewer #19.*last sent 90 ms ago/).waitFor();
  await Overview.getByText('Recent viewer connections',{exact:true}).click();
  await page.locator('#viewer-events').getByText('request cancelled',{exact:true}).waitFor();
  await page.locator('#viewer-events').getByText(/Last sent 108 ms before close/).waitFor();
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await Overview.getByText('Recent viewer connections',{exact:true}).click();
  await page.locator('#overview-filter').selectOption('single');
  await page.locator('#overview-channels').getByText(/One catalogue host/).waitFor();
  await page.waitForFunction(()=>document.querySelectorAll('#overview-channels tbody tr').length===1);
  await page.locator('#overview-filter').selectOption('');
  await page.locator('#overview-channels').getByText('London 32',{exact:true}).waitFor();
  const progress = Overview.getByText('Queue and check progress', {exact:true});
  await progress.press('Enter');
  await Overview.locator('#recruitment').getByText('Oldest verification 27 h ago · 1 roster place last verified at least 24 h ago').waitFor();
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),true);
  await progress.press('Space');
  await Overview.locator('#current-work').getByText('Finding a backup for New York One').waitFor();
  await Overview.locator('#needs-attention').getByText('1 active channel without a confirmed receiving backup.').waitFor();
  await Overview.getByRole('button',{name:'Stop playback'}).click();
  await page.getByRole('dialog').getByText('Stop London 1 for all viewers?').waitFor();
  await page.getByRole('button',{name:'Cancel',exact:true}).click();
  await page.locator('#overview-tuner').selectOption('second');
  await page.locator('#overview-channels').getByText('7/10',{exact:true}).waitFor();
  if (imageDir) {
    await page.emulateMedia({colorScheme:'dark'});
    await page.locator('#status').screenshot({path:join(imageDir,'overview-'+viewport.width+'.png')});
    await page.emulateMedia({colorScheme:null});
  }
  const colour = e => getComputedStyle(e).color;
  assert.equal(await page.locator('.roster-fraction').first().evaluate(colour), await page.locator('.roster-fraction').first().locator('..').evaluate(colour));
  await page.locator('#overview-tuner').selectOption('primary');
  await page.locator('#overview-channels').getByText('London 32',{exact:true}).waitFor();
  const heights = await page.locator('.overview-columns').evaluate(e=>[...e.children].map(x=>x.offsetHeight));
  assert.ok(heights[0] > heights[1]);
  await page.locator('#appearance').selectOption('light');
  await page.reload();
  assert.equal(await page.locator('html').getAttribute('data-appearance'),'light');
  await assertNavigationContrast(page);
  await page.locator('#overview-accounts').getByRole('link',{name:'Account #12',exact:true}).first().click();
  await page.locator('#account-detail').getByText('Consecutive full checks · 3 / 5').waitFor();
  await page.locator('#accounts-title').getByText('2,486 accounts').waitFor();
  await assertNavigationContrast(page);
  await assertPageLayout(page,'#input');
  if (imageDir) await page.screenshot({path:join(imageDir,'sources-light-'+viewport.width+'.png')});
  await page.locator('#appearance').selectOption('dark');
  await assertNavigationContrast(page);
  await page.locator('#appearance').selectOption('light');
  await page.locator('#queue-pages').getByRole('button',{name:'Next'}).click();
  await page.waitForURL('**/*offset=50');
  autofeed.settings = {...initialFeedSettings};
  autofeed.key_set = false;
  autofeed.status.message = 'Autofeed is disabled.';
  await page.getByRole('link',{name:'Autofeed settings'}).click();
  const feed = page.locator('#autofeed');
  const key = feed.getByLabel('Redlisten API key', {exact:true});
  const remove = feed.locator('#autofeed-remove-key');
  const enabled = feed.getByLabel('Enable Autofeed', {exact:true});
  const save = feed.getByRole('button',{name:'Save changes'});
  const discard = feed.getByRole('button',{name:'Discard changes'});
  const savedResult = feed.locator('#autofeed-save-result');
  const keyStatus = feed.locator('#autofeed-key-status');
  await keyStatus.getByText('No key saved.').waitFor();
  if (imageDir) await feed.screenshot({path:join(imageDir,'autofeed-light-'+viewport.width+'.png')});
  assert.equal(await remove.isDisabled(), true);
  const keyLink = feed.getByRole('link',{name:/Get a Redlisten API key/});
  assert.equal(await keyLink.getAttribute('href'), 'https://app.redlisten.com/');
  assert.equal(await keyLink.getAttribute('target'), '_blank');
  assert.equal(await feed.getByRole('button',{name:/^Help:/}).count(), 7);
  const thresholdHelp = feed.getByRole('button',{name:'Help: Refill threshold'});
  const tooltip = page.getByRole('tooltip');
  await thresholdHelp.hover();
  await tooltip.getByText(/across all tuners/).waitFor();
  await page.keyboard.press('Escape');
  await tooltip.waitFor({state:'hidden'});
  await feed.getByLabel('Refill threshold (queued accounts)').focus();
  await page.keyboard.press('Shift+Tab');
  assert.equal(await thresholdHelp.evaluate(button=>button === document.activeElement), true);
  await tooltip.waitFor();
  await page.keyboard.press('Escape');
  await thresholdHelp.click();
  await tooltip.waitFor();
  const bubble = await tooltip.boundingBox();
  assert.ok(bubble.x >= 0 && bubble.x + bubble.width <= viewport.width);
  await page.keyboard.press('Escape');
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth <= innerWidth), true);
  const subreddit = feed.getByLabel('Subreddit',{exact:true});
  const authorised = feed.getByRole('checkbox',{name:/I am authorised/});
  await subreddit.fill('fixture');
  await authorised.check();
  await subreddit.fill('another');
  assert.equal(await authorised.isChecked(), false);
  await authorised.check();
  await key.fill('fixture-only');
  await enabled.check();
  await save.click();
  await keyStatus.getByText(/Key saved/).waitFor();
  assert.equal(await key.inputValue(), '');
  assert.equal(await remove.isEnabled(), true);
  await remove.click();
  await keyStatus.getByText(/Save changes to remove/).waitFor();
  assert.equal(autofeed.key_set, true);
  assert.equal(await enabled.isChecked(), false);
  assert.equal(await key.isDisabled(), true);
  await remove.click();
  assert.equal(await enabled.isChecked(), true);
  await remove.click();
  await discard.click();
  await savedResult.getByText('Unsaved changes discarded.').waitFor();
  assert.equal(await remove.textContent(), 'Remove the stored API key');
  assert.equal(await enabled.isChecked(), true);
  await remove.click();
  await save.click();
  await savedResult.getByText('Settings saved.').waitFor();
  await keyStatus.getByText('No key saved.').waitFor();
  assert.equal(autofeed.key_set, false);
  assert.equal(await remove.isDisabled(), true);
  assert.equal(await enabled.isChecked(), false);
  const beforeActivity = monitorReads;
  await page.getByRole('link',{name:'Activity',exact:true}).click();
  await page.getByText('Switched playback source').click();
  await page.getByRole('link',{name:'Previous account #9'}).waitFor();
  await page.getByRole('link',{name:'Replacement account #12'}).waitFor();
  assert.equal(await page.locator('#recent-events').count(),0);
  assert.equal(await page.getByText('Recent background work',{exact:true}).count(),0);
  await page.evaluate(()=>import('/admin/ui/activity.js').then(m=>m.refresh()));
  assert.equal(monitorReads,beforeActivity,'Activity only needs the event timeline');
  assert.equal(await page.locator('#activity-events details[open]').count(),1);
  if (imageDir) await page.locator('#activity').screenshot({path:join(imageDir,'activity-'+viewport.width+'.png')});
  await page.getByRole('link',{name:'Settings',exact:true}).click();
  await assertNavigationContrast(page);
  await page.locator('#admin nav [aria-current=page]').first().waitFor();
  assert.deepEqual(await page.locator('#admin nav [aria-current=page]').allTextContents(), ['Strike rules']);
  if (viewport.width < 420) {
    const wrapping = await page.locator('.masthead nav a, #admin nav a').evaluateAll(links => links.some(link => {
      const range = document.createRange();
      range.selectNodeContents(link);
      return range.getClientRects().length !== 1;
    }));
    assert.equal(wrapping, false, 'Mobile navigation keeps each label on one line');
  }
  if (imageDir) await page.screenshot({path:join(imageDir,'settings-light-'+viewport.width+'.png')});
  const threshold = page.getByRole('spinbutton',{name:'Account at capacity threshold'});
  await threshold.fill('3');
  await page.getByRole('button',{name:'Save rules'}).click();
  await page.getByRole('dialog').getByText(/Account at capacity · 4/).waitFor();
  await page.getByRole('dialog').getByRole('button',{name:'Confirm'}).click();
  await page.getByText('Strike rules saved.').waitFor();
  assert.equal(rules.account_capacity,3);
  await page.evaluate(() => {location.hash = '#input?account=13';});
  const account = page.locator('#account-detail');
  await account.getByRole('button',{name:'Refresh portal channels'}).click();
  await account.getByText('42 channels imported.').waitFor();
  await page.evaluate(() => {location.hash = '#input?account=14';});
  await account.getByText(/Add an operator playlist URL/).waitFor();
  assert.equal(await account.getByRole('button',{name:'Refresh portal channels'}).count(),0);
  await page.evaluate(() => {location.hash = '#input?view=history&job=31';});
  await page.locator('#import-history').getByText('8 accounts added', {exact:false}).waitFor();
  await page.getByRole('link',{name:'← Import history'}).click();
  await page.locator('#import-history').getByText('No imports yet.').waitFor();
  assert.deepEqual(errors,[]);
  await page.close();
  console.log('PASS real browser UI ' + viewport.width + 'x' + viewport.height);
}
async function testChannelLogos(page, channel, row) {
  const png = await readFile(new URL('../internal/admin/favicon.png', import.meta.url));
  const writes = [];
  await page.route('**/api/channel-logo?*', async route => {
    const request = route.request();
    if (request.method() === 'GET') return route.fulfill({body:png,contentType:'image/png'});
    writes.push([request.method(), new URL(request.url()).search]);
    channel.logo_custom = request.method() === 'POST';
    channel.logo_revision = channel.logo_custom ? 'custom-' + writes.length : 'automatic';
    await route.fulfill({json:{ok:true}});
  });
  // Start in Guide. Editing should reveal the Lineup editor even on a narrow screen.
  await row.getByRole('button',{name:'Edit channel'}).click();
  const editor = page.locator('#logo-editor');
  await editor.getByRole('button',{name:'Upload logo'}).waitFor();
  const name = page.locator('#channel-form [name=name]');
  await name.fill('Unsaved change');
  for (const [index, label] of ['Upload logo','Replace logo'].entries()) {
    const picker = page.waitForEvent('filechooser');
    await editor.getByRole('button',{name:label}).click();
    await (await picker).setFiles({name:'logo.png',mimeType:'image/png',buffer:png});
    await editor.locator('img[src$="v=custom-' + (index+1) + '"]').waitFor();
    await editor.getByText('Custom logo saved.').waitFor();
    assert.equal(await name.inputValue(),'Unsaved change');
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  }
  await editor.getByRole('button',{name:'Use automatic logo'}).click();
  await editor.getByText('Automatic logo selection restored.').waitFor();
  await row.locator('summary img[src$="v=automatic"]').waitFor();
  assert.equal(await editor.locator('#logo-reset').isVisible(), false);
  assert.deepEqual(writes, ['POST','POST','DELETE'].map(method => [method,'?profile_id=primary&id=channel-0']));
  await page.locator('#clear-channel').click();
  assert.equal(await editor.isVisible(), false);
  delete channel.logo_revision;
  delete channel.logo_custom;
}

// Exercise both a failed selected tuner and a superseded request that finishes late.
async function switchTuners(page,first,channels,roster) {
  const second={...first,id:'other',name:'Second tuner',tuner_url:'http://tv.test:39194'};
  const scoped=channels.map(c=>({...c,id:'other-'+c.id,profile_id:second.id}));
  await page.route('**/api/profiles',r=>r.fulfill({json:[first,second]}));
  await page.route('**/api/channels?profile_id=other',r=>r.fulfill({json:scoped}));
  await page.route('**/api/roster?profile_id=other',r=>r.fulfill({json:{
    channels:roster.channels.map(r=>({...r,channel_id:'other-'+r.channel_id}))}}));
  let unavailable=true;
  await page.route('**/api/guide?profile_id=other',r=>unavailable
    ? r.fulfill({status:503,body:'Guide temporarily unavailable'}) : r.fulfill({json:{channels:{}}}));
  const go = hash=>page.evaluate(h=>{location.hash=h;},hash);
  const content=page.locator('#tuner-view');
  const playlist=content.getByRole('textbox',{name:'M3U playlist URL'});
  await go('output?tuner=primary&connect=jellyfin');
  await playlist.waitFor();
  assert.equal(await playlist.inputValue(),first.tuner_url+'/playlist.m3u');
  await go('output?tuner=other&connect=jellyfin&tab=guide');
  await page.getByText('Unable to load this lineup. Retrying shortly.').waitFor();
  assert.equal(await content.isVisible(),false);
  unavailable=false;
  await page.evaluate(()=>import('/admin/ui/output.js').then(m=>m.refresh()));
  await playlist.waitFor();
  assert.equal(await playlist.inputValue(),second.tuner_url+'/playlist.m3u');
  assert.equal(await content.locator('[data-tuner-view="guide"]').isVisible(),true,
    'Guide tab reappears after automatic retry');
  // Parameter-only navigation also changes the open client setup panel.
  await go('output?tuner=other&connect=plex');
  await content.getByRole('textbox',{name:'Tuner address',exact:true}).waitFor();
  await go('output?tuner=other&connect=jellyfin');
  await playlist.waitFor();

  let resume;
  const delayed=new Promise(resolve=>{resume=resolve;});
  await page.route('**/api/guide?profile_id=primary',async r=>{
    await delayed; await r.fulfill({json:{channels:{}}});
  });
  const waiting=page.waitForRequest('**/api/guide?profile_id=primary');
  const staleReply=page.waitForResponse('**/api/guide?profile_id=primary');
  await go('output?tuner=primary&connect=jellyfin');
  await waiting;
  try {
    await go('output?tuner=other&connect=jellyfin');
    await playlist.waitFor();
    assert.equal(await playlist.inputValue(),second.tuner_url+'/playlist.m3u');
  } finally { resume(); }
  await (await staleReply).finished();
  await page.evaluate(()=>import('/admin/ui/output.js').then(m=>m.refresh()));
  assert.equal(await playlist.inputValue(),second.tuner_url+'/playlist.m3u');
  for (const route of ['profiles','channels?profile_id=other','roster?profile_id=other','guide?profile_id=other','guide?profile_id=primary']) {
    await page.unroute('**/api/' + route);
  }
}

async function runReal(admin) {
  const context = await browser.newContext({viewport:viewportSizes[1],httpCredentials:{username:'admin',password:'admin'}});
  const page = await context.newPage();
  const errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  page.on('response',r=>{if(r.url().startsWith(admin+'/api/') && r.status()>=400) errors.push(r.status()+' '+new URL(r.url()).pathname);});
  page.setDefaultTimeout(12000);
  try {
    // The first response can precede the catalogue snapshot. Observe the
    // regular Overview poll so this test issues no extra admin requests.
    const initialMonitor = page.waitForResponse(async r =>
      r.url() === admin+'/api/monitor' && r.ok() && (await r.json()).database.collected > 0);
    await page.goto(admin+'/admin#status');
    const snapshot = await (await initialMonitor).json();
    assert.ok(snapshot.playback_totals.since > 0 && snapshot.playback_totals.since <= snapshot.collected);
    assert.equal(snapshot.playback_totals.starts, 0);
    assert.equal(snapshot.database.coverage.overdue_after_seconds, 86400);
    assert.equal(snapshot.database.coverage.oldest_verification_age_seconds, null);
    assert.equal(snapshot.database.coverage.newest_verification_age_seconds, null);
    const wizard=page.locator('#setup-guide');
    await wizard.locator('#setup-tuner').selectOption('preset:uk-london');
    assert.equal(await wizard.locator('#setup-next').isDisabled(),true,'A fresh tuner needs an explicit guide choice');
    await wizard.locator('#setup-xmltv-on').check();
    await wizard.getByRole('button',{name:'Next',exact:true}).click();
    await wizard.getByRole('heading',{name:'Add a source'}).waitFor();
    await wizard.getByRole('radio',{name:'Use Autofeed',exact:true}).check();
    await wizard.locator('#setup-feed-key').waitFor();
    assert.equal(await wizard.locator('#setup-feed-key').inputValue(),'');
    await wizard.getByRole('radio',{name:/Enter URLs manually/i}).check();
    await wizard.locator('#import-form textarea').waitFor();
    if (imageDir) await wizard.screenshot({path:join(imageDir,'setup-manual-'+viewportSizes[1].width+'.png')});
    // The unpopulated tuner is deliberate. A fresh installation should expose
    // its lineup and XMLTV channel IDs before an operator connects a provider.
    await wizard.getByRole('button',{name:'Skip for now'}).click();
    await page.getByText('Setup saved. Reopen it from Settings → Login & backups.',{exact:true}).waitFor();
    assert.equal(await page.getByRole('dialog',{name:'Setup complete'}).isVisible(),false);
    await page.getByRole('link',{name:'Tuners',exact:true}).click();
    await page.locator('#tuner-directory a').filter({hasText:'London'}).click();
    const tuner=page.locator('#output');
    await tuner.getByRole('button',{name:'Connect to Plex'}).click();
    const address=await tuner.getByRole('textbox',{name:'Tuner address',exact:true}).inputValue();
    assert.equal(new URL(address).hostname,'127.0.0.1');
    const discovery=await fetch(address+'/discover.json').then(async r=>{assert.equal(r.status,200);return r.json();});
    assert.equal(discovery.BaseURL,address);
    await tuner.getByRole('button',{name:'Connect to Jellyfin'}).click();
    const playlistURL=await tuner.getByRole('textbox',{name:'M3U playlist URL'}).inputValue();
    const guideURL=await tuner.getByRole('textbox',{name:'XMLTV guide URL'}).inputValue();
    const [playlist,guide]=await Promise.all([playlistURL,guideURL].map(async url=>{
      assert.equal(new URL(url).origin,address);
      const res=await fetch(url);assert.equal(res.status,200);return res.text();
    }));
    const ids=[...playlist.matchAll(/tvg-id="([^"]+)"/g)].map(m=>m[1]);
    assert.ok(ids.length>50,'London preset should contain a full lineup');
    assert.deepEqual(ids,[...guide.matchAll(/<channel id="([^"]+)">/g)].map(m=>m[1]));
    const health=tuner.getByRole('combobox',{name:'Show channels'});
    await health.selectOption('missing');
    assert.equal(await tuner.locator('.tuner-channels > details:visible').count(),ids.length);
    await health.selectOption('conflict');
    await tuner.getByText('No channels in this group.').waitFor();
    await health.selectOption('missing');
    const row=tuner.locator('.tuner-channels > details:visible').first();
    await row.locator(':scope > summary').click();
    await row.getByRole('button',{name:'Edit channel'}).click();
    const editor = tuner.locator('#logo-editor');
    await editor.locator('#logo-file').setInputFiles(fileURLToPath(new URL('../internal/admin/favicon.png', import.meta.url)));
    await editor.getByText('Custom logo saved.').waitFor();
    await editor.locator('img').evaluate(img => img.decode());
    const withLogo = await (await fetch(playlistURL)).text();
    const logoURL = withLogo.match(/tvg-logo="([^"]+)"/)?.[1];
    assert.equal(new URL(logoURL).origin,address);
    assert.ok((await (await fetch(guideURL)).text()).includes(`<icon src="${logoURL}"`));
    const image = await fetch(logoURL);
    assert.equal(image.status,200);
    assert.equal(image.headers.get('content-type'),'image/png');
    await editor.getByRole('button',{name:'Use automatic logo'}).click();
    await editor.getByText('Automatic logo selection restored.').waitFor();
    assert.equal(await (await fetch(playlistURL)).text(),playlist,'Reset preserves station IDs and playback URLs');
    await tuner.locator('#clear-channel').click();
    await row.getByText('Compare guide sources',{exact:true}).click();
    await row.getByText('No current candidates.',{exact:false}).waitFor();
    await row.getByRole('searchbox',{name:'Find another guide station'}).fill('synthetic-station');
    await row.getByRole('button',{name:'Find station',exact:true}).click();
    await row.getByText('No matching guide stations.').waitFor();
    await tuner.getByRole('link',{name:'Guide',exact:true}).click();
    await tuner.getByRole('button',{name:'Refresh listings'}).click();
    await tuner.getByText('Guide refresh requested.').waitFor();
    await row.locator(':scope > summary').click();
    await tuner.getByRole('link',{name:'Lineup',exact:true}).click();
    for(const size of viewportSizes) {
      await page.setViewportSize(size);
      await tuner.getByRole('button',{name:'Connect to Jellyfin'}).scrollIntoViewIfNeeded();
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
      if(imageDir) await page.screenshot({path:join(imageDir,'lineup-'+size.width+'.png')});
    }
    await page.getByRole('link',{name:'Settings',exact:true}).click();
    await page.getByRole('link',{name:'Guides',exact:true}).click();
    const maintain = page.getByRole('checkbox',{name:'Maintain XMLTV guides'});
    await maintain.waitFor();
    assert.equal(await maintain.isChecked(),true);
    await maintain.uncheck();
    await page.getByText('XMLTV guides are off for all tuners.').waitFor();
    assert.equal((await fetch(guideURL)).status,404);
    assert.equal((await fetch(playlistURL)).status,200);
    for (const size of viewportSizes) {
      await page.setViewportSize(size);
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
      if (imageDir) await page.screenshot({path:join(imageDir,'guides-'+size.width+'.png')});
    }
    await page.getByRole('link',{name:'Tuners',exact:true}).click();
    await page.locator('#tuner-directory a').filter({hasText:'London'}).click();
    await tuner.getByRole('button',{name:'Connect to Jellyfin'}).click();
    await tuner.getByRole('textbox',{name:'M3U playlist URL'}).waitFor();
    assert.equal(await tuner.getByRole('textbox',{name:'XMLTV guide URL'}).count(),0);
    await page.getByRole('link',{name:'Settings',exact:true}).click();
    await page.getByRole('link',{name:'Guides',exact:true}).click();
    await maintain.check();
    await page.getByText('XMLTV follows each tuner’s guide setting.').waitFor();
    assert.equal((await fetch(guideURL)).status,200);
    await page.getByRole('link',{name:'Playback',exact:true}).click();
    await page.locator('#output-settings input').first().waitFor();
    assert.equal(await page.locator('#playback-controls > details').count(),0);
    await page.getByRole('link',{name:'Network',exact:true}).click();
    const network = page.locator('#network-controls');
    await network.getByRole('textbox',{name:'Tuner URL override'}).waitFor();
    assert.deepEqual(await page.locator('#admin nav [aria-current=page]').allTextContents(), ['Network']);
    const url = network.getByRole('textbox',{name:'Tuner URL override'});
    await url.fill('http://preview.test:9192');
    await network.getByRole('button',{name:'Discard changes'}).click();
    assert.equal(await url.inputValue(),'');
    await url.fill('http://preview.test:9192');
    await network.getByRole('button',{name:'Save network settings'}).click();
    await network.getByRole('status').getByText(/Restart Antennarr/).waitFor();
    assert.equal(await network.locator('#network-url').textContent(),address);
    await page.reload();
    assert.equal(await url.inputValue(),'http://preview.test:9192');
    await url.fill('');
    await network.getByRole('button',{name:'Save network settings'}).click();
    await network.getByText('Network settings saved.').waitFor();
    await page.getByRole('link',{name:'Sources',exact:true}).click();
    await page.getByRole('link',{name:'Autofeed settings'}).click();
    const feed = page.locator('#autofeed');
    const key = feed.getByLabel('Redlisten API key',{exact:true});
    const keyStatus = feed.locator('#autofeed-key-status');
    const remove = feed.locator('#autofeed-remove-key');
    const saveFeed = feed.getByRole('button',{name:'Save changes'});
    await keyStatus.getByText('No key saved.').waitFor();
    await key.fill('fixture-only');
    await saveFeed.click();
    await keyStatus.getByText(/Key saved/).waitFor();
    assert.equal(await key.inputValue(), '');
    assert.equal(await feed.getByLabel('Enable Autofeed',{exact:true}).isChecked(), false);
    await remove.click();
    await saveFeed.click();
    await keyStatus.getByText('No key saved.').waitFor();
    assert.equal(await remove.isDisabled(), true);
    const settings = await page.evaluate(async () => {
      const response = await fetch('/api/autofeed');
      return response.json();
    });
    assert.equal(settings.key_set, false);
    assert.equal(settings.settings.enabled, false);
    assert.deepEqual(errors,[]);
    console.log('PASS production server UI: wizard, client URLs, channel logos, guide actions, network settings, Autofeed key save/removal, and responsive layout');
  } finally { await context.close(); }
}

try {
  if (imageDir) await mkdir(imageDir,{recursive:true});
  if (server) await runReal(server);
  else for(const viewport of viewportSizes) await run(viewport);
} finally { await browser.close(); }
if (!server) {
  const runner=fileURLToPath(new URL('./alpha12/browser.py',import.meta.url));
  execFileSync('python3',['-B',runner],{stdio:'inherit'});
}
