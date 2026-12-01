import { Component, signal } from '@angular/core';
import { RouterOutlet } from '@angular/router';
import { greeting } from '../../../shared/greeting';

@Component({
  imports: [RouterOutlet],
  selector: 'app-root',
  styleUrl: './app.css',
  templateUrl: './app.html',
})
export class App {
  protected readonly title = signal(greeting);
}
