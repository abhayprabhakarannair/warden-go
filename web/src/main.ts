import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';
import { home } from './lib/home.svelte';

home.start();
mount(App, { target: document.getElementById('app')! });
