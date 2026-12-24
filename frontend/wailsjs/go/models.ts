export namespace app {
	
	export class AboutInfo {
	    appName: string;
	    appVersion: string;
	    appAuthor: string;
	    appURL: string;
	    bilibiliURL: string;
	    appDesc: string;
	    sponsorURL: string;
	    n2nVersion: string;
	    n2nBundledVer: string;
	    n2nNeedsUpgrade: boolean;
	    n2nFound: boolean;
	    tapVersion: string;
	    tapBundledVer: string;
	    tapNeedsUpgrade: boolean;
	    tapAdapterFound: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AboutInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.appName = source["appName"];
	        this.appVersion = source["appVersion"];
	        this.appAuthor = source["appAuthor"];
	        this.appURL = source["appURL"];
	        this.bilibiliURL = source["bilibiliURL"];
	        this.appDesc = source["appDesc"];
	        this.sponsorURL = source["sponsorURL"];
	        this.n2nVersion = source["n2nVersion"];
	        this.n2nBundledVer = source["n2nBundledVer"];
	        this.n2nNeedsUpgrade = source["n2nNeedsUpgrade"];
	        this.n2nFound = source["n2nFound"];
	        this.tapVersion = source["tapVersion"];
	        this.tapBundledVer = source["tapBundledVer"];
	        this.tapNeedsUpgrade = source["tapNeedsUpgrade"];
	        this.tapAdapterFound = source["tapAdapterFound"];
	    }
	}
	export class ConfigInfo {
	    community: string;
	    ip: string;
	    keyMasked: string;
	    keySet: boolean;
	    supernode: string;
	
	    static createFrom(source: any = {}) {
	        return new ConfigInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.community = source["community"];
	        this.ip = source["ip"];
	        this.keyMasked = source["keyMasked"];
	        this.keySet = source["keySet"];
	        this.supernode = source["supernode"];
	    }
	}
	export class ConnectionDetails {
	    connected: boolean;
	    virtualIP: string;
	    nodeName: string;
	    status: string;
	    sponsorURL: string;
	
	    static createFrom(source: any = {}) {
	        return new ConnectionDetails(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.connected = source["connected"];
	        this.virtualIP = source["virtualIP"];
	        this.nodeName = source["nodeName"];
	        this.status = source["status"];
	        this.sponsorURL = source["sponsorURL"];
	    }
	}
	export class ExpressError {
	    code: string;
	    message: string;
	    retryable: boolean;
	    action?: string;
	
	    static createFrom(source: any = {}) {
	        return new ExpressError(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.code = source["code"];
	        this.message = source["message"];
	        this.retryable = source["retryable"];
	        this.action = source["action"];
	    }
	}
	export class ExpressPeer {
	    id: string;
	    name: string;
	    netbirdIp: string;
	    connected: boolean;
	    path: string;
	
	    static createFrom(source: any = {}) {
	        return new ExpressPeer(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.netbirdIp = source["netbirdIp"];
	        this.connected = source["connected"];
	        this.path = source["path"];
	    }
	}
	export class ExpressService {
	    installed: boolean;
	    running: boolean;
	    version: string;
	    expectedVersion: string;
	    repairRequired: boolean;
	    updateAvailable: boolean;
	    daemonNeedsSetup: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ExpressService(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.installed = source["installed"];
	        this.running = source["running"];
	        this.version = source["version"];
	        this.expectedVersion = source["expectedVersion"];
	        this.repairRequired = source["repairRequired"];
	        this.updateAvailable = source["updateAvailable"];
	        this.daemonNeedsSetup = source["daemonNeedsSetup"];
	    }
	}
	export class ExpressState {
	    state: string;
	    roomId: string;
	    roomCodeMasked: string;
	    localIp: string;
	    connectedPath: string;
	    peers: ExpressPeer[];
	    peersStale: boolean;
	    service: ExpressService;
	    error?: ExpressError;
	    busyCommand: string;
	    hasSavedRoom: boolean;
	    disconnected: boolean;
	    daemonPreparing: boolean;
	    roomCode: string;
	    relayEnabled: boolean;
	    relayBlocked: boolean;
	    isOwner: boolean;
	    ownerIp?: string;
	
	    static createFrom(source: any = {}) {
	        return new ExpressState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.roomId = source["roomId"];
	        this.roomCodeMasked = source["roomCodeMasked"];
	        this.localIp = source["localIp"];
	        this.connectedPath = source["connectedPath"];
	        this.peers = this.convertValues(source["peers"], ExpressPeer);
	        this.peersStale = source["peersStale"];
	        this.service = this.convertValues(source["service"], ExpressService);
	        this.error = this.convertValues(source["error"], ExpressError);
	        this.busyCommand = source["busyCommand"];
	        this.hasSavedRoom = source["hasSavedRoom"];
	        this.disconnected = source["disconnected"];
	        this.daemonPreparing = source["daemonPreparing"];
	        this.roomCode = source["roomCode"];
	        this.relayEnabled = source["relayEnabled"];
	        this.relayBlocked = source["relayBlocked"];
	        this.isOwner = source["isOwner"];
	        this.ownerIp = source["ownerIp"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ModeInfo {
	    current: string;
	    nickname: string;
	    roomApiUrl: string;
	
	    static createFrom(source: any = {}) {
	        return new ModeInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.current = source["current"];
	        this.nickname = source["nickname"];
	        this.roomApiUrl = source["roomApiUrl"];
	    }
	}
	export class NodeInfo {
	    name: string;
	    address: string;
	
	    static createFrom(source: any = {}) {
	        return new NodeInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.address = source["address"];
	    }
	}
	export class NodeLatencyInfo {
	    name: string;
	    address: string;
	    latency: number;
	
	    static createFrom(source: any = {}) {
	        return new NodeLatencyInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.address = source["address"];
	        this.latency = source["latency"];
	    }
	}
	export class PingResult {
	    host: string;
	    reachable: boolean;
	    rttMs: number;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new PingResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.host = source["host"];
	        this.reachable = source["reachable"];
	        this.rttMs = source["rttMs"];
	        this.error = source["error"];
	    }
	}
	export class PluginDebugInfo {
	    state: string;
	    isHost: boolean;
	    hostIP: string;
	    myIP: string;
	    community: string;
	    connected: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PluginDebugInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.isHost = source["isHost"];
	        this.hostIP = source["hostIP"];
	        this.myIP = source["myIP"];
	        this.community = source["community"];
	        this.connected = source["connected"];
	    }
	}
	export class TapUpgradeInfo {
	    needsUpgrade: boolean;
	    installedVersion: string;
	    bundledVersion: string;
	    dismissed: boolean;
	
	    static createFrom(source: any = {}) {
	        return new TapUpgradeInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.needsUpgrade = source["needsUpgrade"];
	        this.installedVersion = source["installedVersion"];
	        this.bundledVersion = source["bundledVersion"];
	        this.dismissed = source["dismissed"];
	    }
	}

}

export namespace civ6 {
	
	export class IPv6Status {
	    active: boolean;
	    isHost: boolean;
	    shareCode?: string;
	    hostAddr?: string;
	    injected: boolean;
	    patchMsg?: string;
	
	    static createFrom(source: any = {}) {
	        return new IPv6Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.active = source["active"];
	        this.isHost = source["isHost"];
	        this.shareCode = source["shareCode"];
	        this.hostAddr = source["hostAddr"];
	        this.injected = source["injected"];
	        this.patchMsg = source["patchMsg"];
	    }
	}

}

export namespace diagnose {
	
	export class CheckItem {
	    id: string;
	    title: string;
	    verdict: string;
	    impact: string;
	    detail: string;
	    evidence?: string;
	    fixSuggestion?: string;
	    fixAction?: string;
	
	    static createFrom(source: any = {}) {
	        return new CheckItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.title = source["title"];
	        this.verdict = source["verdict"];
	        this.impact = source["impact"];
	        this.detail = source["detail"];
	        this.evidence = source["evidence"];
	        this.fixSuggestion = source["fixSuggestion"];
	        this.fixAction = source["fixAction"];
	    }
	}
	export class Report {
	    items: CheckItem[];
	    summary: string;
	    meta: string;
	    text: string;
	
	    static createFrom(source: any = {}) {
	        return new Report(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], CheckItem);
	        this.summary = source["summary"];
	        this.meta = source["meta"];
	        this.text = source["text"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace natdetect {
	
	export class NATResult {
	    type: string;
	    localIp: string;
	    localPort: number;
	    publicIp: string;
	    publicPort: number;
	    suggestion: string;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new NATResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.localIp = source["localIp"];
	        this.localPort = source["localPort"];
	        this.publicIp = source["publicIp"];
	        this.publicPort = source["publicPort"];
	        this.suggestion = source["suggestion"];
	        this.error = source["error"];
	    }
	}

}

export namespace plugin {
	
	export class Action {
	    id: string;
	    label: string;
	    enabled: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Action(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.label = source["label"];
	        this.enabled = source["enabled"];
	    }
	}
	export class Meta {
	    id: string;
	    name: string;
	    description: string;
	    game: string;
	    runtime_dir: string;
	    requires_admin: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Meta(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.description = source["description"];
	        this.game = source["game"];
	        this.runtime_dir = source["runtime_dir"];
	        this.requires_admin = source["requires_admin"];
	    }
	}
	export class Status {
	    state: string;
	    message: string;
	    details: Record<string, string>;
	    actions: Action[];
	
	    static createFrom(source: any = {}) {
	        return new Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.message = source["message"];
	        this.details = source["details"];
	        this.actions = this.convertValues(source["actions"], Action);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace updater {
	
	export class UpdateInfo {
	    hasUpdate: boolean;
	    currentVersion: string;
	    latestVersion: string;
	    downloadUrl?: string;
	    sha256?: string;
	    size?: number;
	    releaseNotes?: string;
	    minVersion?: string;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.hasUpdate = source["hasUpdate"];
	        this.currentVersion = source["currentVersion"];
	        this.latestVersion = source["latestVersion"];
	        this.downloadUrl = source["downloadUrl"];
	        this.sha256 = source["sha256"];
	        this.size = source["size"];
	        this.releaseNotes = source["releaseNotes"];
	        this.minVersion = source["minVersion"];
	        this.error = source["error"];
	    }
	}

}

