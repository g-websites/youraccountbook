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

	export class BillImportResult {
	    provider: string;
	    file_name: string;
	    total: number;
	    imported: number;
	    expense_count: number;
	    income_count: number;
	    duplicate_count: number;
	    internal_count: number;
	    invalid_count: number;
	    created_accounts: string[];
	    existing_accounts: string[];
	
	    static createFrom(source: any = {}) {
	        return new BillImportResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.provider = source["provider"];
	        this.file_name = source["file_name"];
	        this.total = source["total"];
	        this.imported = source["imported"];
	        this.expense_count = source["expense_count"];
	        this.income_count = source["income_count"];
	        this.duplicate_count = source["duplicate_count"];
	        this.internal_count = source["internal_count"];
	        this.invalid_count = source["invalid_count"];
	        this.created_accounts = source["created_accounts"];
	        this.existing_accounts = source["existing_accounts"];
	    }
	}

}

