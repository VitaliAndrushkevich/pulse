/**
 * AwsCredentialStore — admin-only AWS credential list with CRUD and test.
 *
 * Only metadata (name, key id hint) is held here. Secrets are passed through to
 * the API and never stored, logged or kept in state.
 */

import type {
	AwsCredential,
	AwsCredentialTestResult,
	CreateAwsCredentialRequest,
	UpdateAwsCredentialRequest,
} from '#lib/types.ts';
import {
	listAwsCredentials,
	createAwsCredential,
	updateAwsCredential,
	deleteAwsCredential,
	testAwsCredential,
} from '#lib/api.ts';

let credentials = $state<AwsCredential[]>([]);
let loading = $state<boolean>(false);
let error = $state<boolean>(false);

async function fetchCredentials(): Promise<void> {
	loading = true;
	error = false;
	try {
		const result = await listAwsCredentials(1, 100);
		credentials = result.data;
	} catch {
		error = true;
	} finally {
		loading = false;
	}
}

async function create(data: CreateAwsCredentialRequest): Promise<AwsCredential> {
	const created = await createAwsCredential(data);
	await fetchCredentials();
	return created;
}

async function update(id: string, data: UpdateAwsCredentialRequest): Promise<AwsCredential> {
	const updated = await updateAwsCredential(id, data);
	credentials = credentials.map((c) => (c.id === id ? updated : c));
	return updated;
}

async function remove(id: string): Promise<void> {
	await deleteAwsCredential(id);
	credentials = credentials.filter((c) => c.id !== id);
}

async function test(id: string): Promise<AwsCredentialTestResult> {
	return testAwsCredential(id);
}

function clear(): void {
	credentials = [];
	loading = false;
	error = false;
}

export const awsCredentialStore = {
	get credentials(): AwsCredential[] {
		return credentials;
	},
	get loading(): boolean {
		return loading;
	},
	get error(): boolean {
		return error;
	},
	fetchCredentials,
	create,
	update,
	remove,
	test,
	clear,
};
