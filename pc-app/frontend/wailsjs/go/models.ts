export namespace models {
	
	export class RestoreResult {
	    ok: boolean;
	    backup: string;
	
	    static createFrom(source: any = {}) {
	        return new RestoreResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.backup = source["backup"];
	    }
	}

}

