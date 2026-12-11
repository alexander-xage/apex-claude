import '@fontsource-variable/fira-code';
import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';

const target = document.getElementById('app');
if (!target) {
  throw new Error('Root mount element #app not found');
}

const app = mount(App, { target });

export default app;
